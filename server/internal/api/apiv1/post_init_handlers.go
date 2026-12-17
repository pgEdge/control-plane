package apiv1

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	api "github.com/pgEdge/control-plane/api/apiv1/gen/control_plane"
	"github.com/pgEdge/control-plane/server/internal/cluster"
	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/ds"
	"github.com/pgEdge/control-plane/server/internal/etcd"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/pgbackrest"
	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/version"
	"github.com/pgEdge/control-plane/server/internal/workflows"
	"github.com/pgEdge/control-plane/server/internal/workflows/activities"
)

var _ api.Service = (*PostInitHandlers)(nil)

type PostInitHandlers struct {
	cfg         config.Config
	logger      zerolog.Logger
	etcd        etcd.Etcd
	hostSvc     *host.Service
	dbSvc       *database.Service
	taskSvc     *task.Service
	workflowSvc *workflows.Service
	clusterSvc  *cluster.Service
}

func NewPostInitHandlers(
	cfg config.Config,
	logger zerolog.Logger,
	etcd etcd.Etcd,
	hostSvc *host.Service,
	dbSvc *database.Service,
	taskSvc *task.Service,
	workflowSvc *workflows.Service,
	clusterSvc *cluster.Service,
) *PostInitHandlers {
	return &PostInitHandlers{
		cfg:         cfg,
		logger:      logger,
		etcd:        etcd,
		hostSvc:     hostSvc,
		dbSvc:       dbSvc,
		taskSvc:     taskSvc,
		workflowSvc: workflowSvc,
		clusterSvc:  clusterSvc,
	}
}

func (s *PostInitHandlers) GetJoinToken(ctx context.Context) (*api.ClusterJoinToken, error) {
	token, err := s.etcd.JoinToken(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	return &api.ClusterJoinToken{
		Token:      token,
		ServerUrls: GetServerURLs(s.cfg),
	}, nil
}

func GetServerURLs(cfg config.Config) []string {
	scheme := "http"
	if cfg.HTTP.ServerCert != "" && cfg.HTTP.ServerKey != "" {
		scheme = "https"
	}
	var urls []string
	for _, a := range cfg.PeerAddresses {
		u := url.URL{
			Scheme: scheme,
			Host:   net.JoinHostPort(a, strconv.Itoa(cfg.HTTP.Port)),
		}
		urls = append(urls, u.String())
	}

	return urls
}

func (s *PostInitHandlers) GetJoinOptions(ctx context.Context, req *api.ClusterJoinRequest) (*api.ClusterJoinOptions, error) {
	if err := s.etcd.VerifyJoinToken(ctx, req.Token); err != nil {
		return nil, apiErr(err)
	}

	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, apiErr(err)
	}

	// Validate that the host ID is unique in the cluster
	if err := validateHostIDUniqueness(ctx, s.hostSvc, hostID); err != nil {
		return nil, apiErr(err)
	}

	creds, err := s.etcd.AddHost(ctx, etcd.HostCredentialOptions{
		HostID:              hostID,
		Addresses:           req.Addresses,
		EmbeddedEtcdEnabled: req.EmbeddedEtcdEnabled,
	})
	if err != nil {
		return nil, apiErr(err)
	}

	leader, err := s.etcd.Leader(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.ClusterJoinOptions{
		Leader: &api.EtcdClusterMember{
			Name:       leader.Name,
			PeerUrls:   leader.PeerURLs,
			ClientUrls: leader.ClientURLs,
		},
		Credentials: &api.ClusterCredentials{
			Username:   creds.Username,
			Password:   creds.Password,
			CaCert:     base64.StdEncoding.EncodeToString(creds.CaCert),
			ClientCert: base64.StdEncoding.EncodeToString(creds.ClientCert),
			ClientKey:  base64.StdEncoding.EncodeToString(creds.ClientKey),
			ServerCert: base64.StdEncoding.EncodeToString(creds.ServerCert),
			ServerKey:  base64.StdEncoding.EncodeToString(creds.ServerKey),
		},
	}, nil
}

func (s *PostInitHandlers) ServiceDescription(ctx context.Context) (string, error) {
	return "", ErrNotImplemented
}

func (s *PostInitHandlers) GetCluster(ctx context.Context) (*api.Cluster, error) {
	hosts, err := s.hostSvc.GetAllHosts(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	apiHosts := make([]*api.Host, len(hosts))
	for idx, h := range hosts {
		apiHosts[idx] = hostToAPI(h)
	}

	storedCluster, err := s.clusterSvc.Get(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	cluster := &api.Cluster{
		ID:     api.Identifier(storedCluster.ID),
		Hosts:  apiHosts,
		Status: &api.ClusterStatus{State: "available"},
	}

	return cluster, nil
}

func (s *PostInitHandlers) RotateCa(ctx context.Context) (*api.RotateCAResponse, error) {
	if _, err := s.hostSvc.CheckRotationReady(ctx); err != nil {
		return nil, apiErr(err)
	}
	// The workflow checks this again before each round, but failing here
	// gives quicker feedback.
	dbs, err := s.dbSvc.GetDatabases(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	for _, db := range dbs {
		if !database.DatabaseStateModifiable(db.RawState) {
			return nil, newAPIError(errDatabaseNotModifiable, fmt.Sprintf("database '%s' is %s", db.DatabaseID, db.RawState))
		}
	}

	clusterID, err := s.clusterID(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	t, err := s.workflowSvc.RotateCA(ctx, clusterID)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.RotateCAResponse{
		Task: taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) ListClusterTasks(ctx context.Context, req *api.ListClusterTasksPayload) (*api.ListClusterTasksResponse, error) {
	options, err := taskListOptionsFromCluster(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}
	clusterID, err := s.clusterID(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	tasks, err := s.taskSvc.GetTasks(ctx, task.ScopeCluster, clusterID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.ListClusterTasksResponse{
		Tasks: tasksToAPI(tasks),
	}, nil
}

func (s *PostInitHandlers) GetClusterTask(ctx context.Context, req *api.GetClusterTaskPayload) (*api.Task, error) {
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}
	clusterID, err := s.clusterID(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeCluster, clusterID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskToAPI(t), nil
}

func (s *PostInitHandlers) GetClusterTaskLog(ctx context.Context, req *api.GetClusterTaskLogPayload) (*api.TaskLog, error) {
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}
	options, err := taskLogOptionsFromCluster(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}
	clusterID, err := s.clusterID(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeCluster, clusterID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}
	log, err := s.taskSvc.GetTaskLog(ctx, task.ScopeCluster, clusterID, taskID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskLogToAPI(log, t.Status), nil
}

func (s *PostInitHandlers) clusterID(ctx context.Context) (string, error) {
	stored, err := s.clusterSvc.Get(ctx)
	if err != nil {
		return "", err
	}
	return stored.ID, nil
}

func (s *PostInitHandlers) ListHosts(ctx context.Context) (*api.ListHostsResponse, error) {
	hosts, err := s.hostSvc.GetAllHosts(ctx)
	if err != nil {
		return nil, apiErr(err)
	}
	apiHosts := make([]*api.Host, len(hosts))

	for idx, h := range hosts {
		apiHosts[idx] = hostToAPI(h)
	}
	return &api.ListHostsResponse{Hosts: apiHosts}, nil
}

func (s *PostInitHandlers) GetHost(ctx context.Context, req *api.GetHostPayload) (*api.Host, error) {
	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, apiErr(err)
	}
	host, err := s.hostSvc.GetHost(ctx, hostID)
	if err != nil {
		return nil, apiErr(err)
	}
	return hostToAPI(host), nil
}

func (s *PostInitHandlers) RemoveHost(ctx context.Context, req *api.RemoveHostPayload) (*api.RemoveHostResponse, error) {
	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, apiErr(err)
	}

	if err := s.validateHostRemoval(ctx, hostID, req.Force); err != nil {
		return nil, err
	}

	dbs, err := s.dbSvc.GetDatabases(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	updated, err := s.prepareDatabaseUpdates(ctx, hostID, dbs)
	if err != nil {
		return nil, apiErr(err)
	}

	output, err := s.workflowSvc.RemoveHost(ctx, hostID, updated...)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.RemoveHostResponse{
		Task:                taskToAPI(output.Task),
		UpdateDatabaseTasks: tasksToAPI(output.DatabaseTasks),
	}, nil
}

// validateHostRemoval checks if the host can be safely removed from the cluster.
func (s *PostInitHandlers) validateHostRemoval(ctx context.Context, hostID string, force bool) error {
	if hostID == s.cfg.HostID {
		return makeInvalidInputErr(errors.New("a host cannot remove itself from the cluster"))
	}

	_, err := s.hostSvc.GetHost(ctx, hostID)
	if errors.Is(err, host.ErrHostNotFound) {
		return ErrHostNotFound
	} else if err != nil {
		return apiErr(err)
	}

	// Check for running instances if not forced
	if !force {
		count, err := s.dbSvc.InstanceCountForHost(ctx, hostID)
		if err != nil {
			return apiErr(err)
		}
		if count != 0 {
			return makeInvalidInputErr(errors.New("cannot remove host with running instances"))
		}
	}

	return nil
}

// prepareDatabaseUpdates prepares all databases in the cluster to be updated
// by the remove host workflow. Databases with instances on the removed host
// have the host removed from their specs. Every other database is updated with
// its current spec so that its Patroni configuration no longer refers to the
// removed host if it was an Etcd server.
func (s *PostInitHandlers) prepareDatabaseUpdates(ctx context.Context, hostID string, dbs []*database.Database) ([]*database.Database, error) {
	updated := make([]*database.Database, 0, len(dbs))
	for _, db := range dbs {
		if !hasInstanceOnHost(db, hostID) {
			if !database.DatabaseStateModifiable(db.RawState) {
				// This database will still pick up the Etcd membership change
				// the next time it's updated.
				s.logger.Warn().
					Str("database_id", db.DatabaseID).
					Str("host_id", hostID).
					Str("state", string(db.RawState)).
					Msg("skipping update for database that is not in a modifiable state")
				continue
			}
		} else if ok := db.Spec.RemoveHost(hostID); !ok {
			return nil, fmt.Errorf("%s host id not found/removed", hostID)
		}

		updatedDB, err := s.dbSvc.UpdateDatabase(ctx, database.DatabaseStateModifying, db.Spec)
		if err != nil {
			return nil, fmt.Errorf("failed to update database: %w", err)
		}

		updated = append(updated, updatedDB)
	}

	return updated, nil
}

func hasInstanceOnHost(db *database.Database, hostID string) bool {
	return slices.ContainsFunc(db.Instances, func(instance *database.Instance) bool {
		return instance.HostID == hostID
	})
}

// ListDatabases fetches all databases from the database service and converts them to API format.
func (s *PostInitHandlers) ListDatabases(ctx context.Context, req *api.ListDatabasesPayload) (*api.ListDatabasesResponse, error) {
	// Fetch databases from the database service
	databases, err := s.dbSvc.GetDatabases(ctx)
	if err != nil {
		return nil, apiErr(err)
	}

	// Ensure we return an empty (non-nil) slice if no databases found
	if len(databases) == 0 {
		return &api.ListDatabasesResponse{
			Databases: []*api.DatabaseSummary{},
		}, nil
	}

	// Preallocate the output slice with the length of the databases
	apiDatabases := make([]*api.DatabaseSummary, 0, len(databases))
	for _, db := range databases {
		apiDB := databaseToSummaryAPI(db)
		if apiDB != nil {
			if includesAvailableUpgrades(req.Include) {
				if version, err := ds.ParsePgEdgeVersion(db.Spec.PostgresVersion, db.Spec.SpockVersion); err == nil {
					apiDB.AvailableUpgrades = availableUpgradesToAPI(s.dbSvc.AvailableUpgrades(version))
				} else {
					s.logger.Warn().
						Str("database_id", db.DatabaseID).
						Str("postgres_version", db.Spec.PostgresVersion).
						Str("spock_version", db.Spec.SpockVersion).
						Err(err).
						Msg("could not parse database version for available_upgrades")
				}
			}
			apiDatabases = append(apiDatabases, apiDB)
		}
	}

	return &api.ListDatabasesResponse{
		Databases: apiDatabases,
	}, nil
}

func (s *PostInitHandlers) CreateDatabase(ctx context.Context, req *api.CreateDatabaseRequest) (*api.CreateDatabaseResponse, error) {
	// No existing services on a create, so every service must supply its own
	// secrets.
	spec, err := apiToDatabaseSpec(s.cfg.Orchestrator, req.ID, req.TenantID, req.Spec, nil)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}
	if err := validateDatabaseCreate(req.Spec); err != nil {
		return nil, makeInvalidInputErr(err)
	}
	if spec.DatabaseID != "" {
		_, err = s.dbSvc.GetDatabase(ctx, spec.DatabaseID)
		if err != nil && !errors.Is(err, database.ErrDatabaseNotFound) {
			return nil, apiErr(fmt.Errorf("got unexpected error while checking for existing database: %w", err))
		} else if err == nil {
			return nil, ErrDatabaseAlreadyExists
		}
	}

	err = s.dbSvc.PopulateSpecDefaults(ctx, spec, nil)
	if err != nil {
		return nil, makeInvalidInputErr(fmt.Errorf("failed to validate database spec: %w", err))
	}

	if err := s.validateSpecHostsResponding(ctx, spec); err != nil {
		return nil, err
	}

	// Full validation on create (no PreviousSpec, not delta mode).
	input := &workflows.ValidateSpecInput{
		DatabaseID:   spec.DatabaseID,
		Spec:         spec,
		PreviousSpec: nil,
	}
	output, err := s.workflowSvc.ValidateSpec(ctx, input)
	if err != nil {
		return nil, apiErr(err)
	}
	if !output.Valid {
		return nil, makeInvalidInputErr(errors.New(strings.Join(output.Errors, "\n")))
	}

	db, err := s.dbSvc.CreateDatabase(ctx, spec)
	if err != nil {
		return nil, apiErr(err)
	}

	t, err := s.workflowSvc.CreateDatabase(ctx, db)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.CreateDatabaseResponse{
		Database: databaseToAPI(db),
		Task:     taskToAPI(t),
	}, nil
}

// validateSpecHostsResponding fails fast if any host that the spec uses is
// unreachable, rather than waiting for the ValidateSpec workflow to time out.
func (s *PostInitHandlers) validateSpecHostsResponding(ctx context.Context, spec *database.Spec) error {
	hostIDs := ds.NewSet[string]()
	for _, node := range spec.Nodes {
		hostIDs.Add(node.HostIDs...)
	}
	for _, svc := range spec.Services {
		hostIDs.Add(svc.HostIDs...)
	}
	hosts, err := s.hostSvc.GetHosts(ctx, hostIDs.ToSlice())
	if err != nil {
		return apiErr(fmt.Errorf("failed to get hosts: %w", err))
	}
	if err := validateHostsResponding(hosts); err != nil {
		return makeInvalidInputErr(err)
	}
	return nil
}

func (s *PostInitHandlers) GetDatabase(ctx context.Context, req *api.GetDatabasePayload) (*api.Database, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	result := databaseToAPI(db)
	if includesAvailableUpgrades(req.Include) {
		if version, err := ds.ParsePgEdgeVersion(db.Spec.PostgresVersion, db.Spec.SpockVersion); err == nil {
			result.AvailableUpgrades = availableUpgradesToAPI(s.dbSvc.AvailableUpgrades(version))
		} else {
			s.logger.Warn().
				Str("database_id", databaseID).
				Str("postgres_version", db.Spec.PostgresVersion).
				Str("spock_version", db.Spec.SpockVersion).
				Err(err).
				Msg("could not parse database version for available_upgrades")
		}
	}
	return result, nil
}

func (s *PostInitHandlers) UpdateDatabase(ctx context.Context, req *api.UpdateDatabasePayload) (*api.UpdateDatabaseResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	existing, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	// A service already present in the stored spec may omit secrets that GET
	// stripped from a prior read (see ServiceSpec.DefaultOptionalFieldsFrom) —
	// tell validation which services those are so it doesn't reject the
	// omission before the merge below has a chance to restore the stored
	// value. A newly added service must still supply its own secrets.
	existingServiceIDs := make(ds.Set[string], len(existing.Spec.Services))
	for _, svc := range existing.Spec.Services {
		existingServiceIDs.Add(svc.ServiceID)
	}

	spec, err := apiToDatabaseSpec(s.cfg.Orchestrator, &req.DatabaseID, req.Request.TenantID, req.Request.Spec, existingServiceIDs)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}
	// API-level update validation:
	// ensure that for any newly added nodes, source_node (if set) refers
	// only to nodes that exist in the old spec.
	if err := validateDatabaseUpdate(existing.Spec, req.Request.Spec); err != nil {
		return nil, makeInvalidInputErr(err)
	}
	if err := validatePrimaryNotRemoved(existing.Instances, spec, req.RemoveHost); err != nil {
		return nil, makeInvalidInputErr(err)
	}
	// Copy optional fields from the previous spec to the current spec if they
	// are unset. This also restores service secrets omitted from an existing
	// service's config (see ServiceSpec.DefaultOptionalFieldsFrom).
	spec.DefaultOptionalFieldsFrom(existing.Spec)

	err = s.dbSvc.PopulateSpecDefaults(ctx, spec, existing.Spec)
	if err != nil {
		return nil, makeInvalidInputErr(fmt.Errorf("failed to validate database spec: %w", err))
	}
	if err := s.validateSpecHostsResponding(ctx, spec); err != nil {
		return nil, err
	}

	input := &workflows.ValidateSpecInput{
		DatabaseID:   spec.DatabaseID,
		Spec:         spec,
		PreviousSpec: existing.Spec,
	}
	output, err := s.workflowSvc.ValidateSpec(ctx, input)
	if err != nil {
		return nil, apiErr(err)
	}
	if !output.Valid {
		return nil, makeInvalidInputErr(errors.New(strings.Join(output.Errors, "\n")))
	}

	db, err := s.dbSvc.UpdateDatabase(ctx, database.DatabaseStateModifying, spec)
	if err != nil {
		return nil, apiErr(err)
	}

	prevState := db.State
	t, err := s.workflowSvc.UpdateDatabase(ctx, db, req.ForceUpdate, req.RemoveHost...)
	if err != nil {
		restorationErr := s.dbSvc.UpdateDatabaseState(ctx, db.DatabaseID, db.State, prevState)
		if restorationErr != nil {
			s.logger.Err(restorationErr).Msg("failed to roll back database state change")
		}
		return nil, apiErr(err)
	}

	return &api.UpdateDatabaseResponse{
		Database: databaseToAPI(db),
		Task:     taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) ApplyUpgrade(ctx context.Context, req *api.ApplyUpgradePayload) (*api.ApplyUpgradeResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	result, err := s.dbSvc.ApplyUpgrade(ctx, databaseID, req.Request.Image)
	if err != nil {
		return nil, apiErr(err)
	}

	t, err := s.workflowSvc.UpgradeDatabase(ctx, result.Database)
	if err != nil {
		if rollbackErr := s.dbSvc.RollbackApplyUpgrade(ctx, result); rollbackErr != nil {
			s.logger.Err(rollbackErr).Msg("failed to roll back upgrade after workflow trigger failure")
		}
		return nil, apiErr(err)
	}

	return &api.ApplyUpgradeResponse{
		Database: databaseToAPI(result.Database),
		Task:     taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) DeleteDatabase(ctx context.Context, req *api.DeleteDatabasePayload) (*api.DeleteDatabaseResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}
	if !req.Force && !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	// Use the raw stored state as the guard for this transition.
	prevState := db.RawState
	err = s.dbSvc.UpdateDatabaseState(ctx, db.DatabaseID, prevState, database.DatabaseStateDeleting)
	if err != nil {
		return nil, apiErr(err)
	}

	t, err := s.workflowSvc.DeleteDatabase(ctx, db)

	if err != nil {
		restorationErr := s.dbSvc.UpdateDatabaseState(ctx, db.DatabaseID, database.DatabaseStateDeleting, prevState)
		if restorationErr != nil {
			s.logger.Err(restorationErr).Msg("failed to roll back database state change")
		}
		return nil, apiErr(err)
	}

	return &api.DeleteDatabaseResponse{
		Task: taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) BackupDatabaseNode(ctx context.Context, req *api.BackupDatabaseNodePayload) (*api.BackupDatabaseNodeResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	_, err = IsNodeAvailable(db, req.NodeName)
	if err != nil {
		return nil, err
	}

	if !req.Force && !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	node, err := db.Spec.Node(req.NodeName)
	if err != nil {
		return nil, apiErr(err)
	}
	if node.BackupConfig == nil && db.Spec.BackupConfig == nil {
		return nil, makeInvalidInputErr(errors.New("backups are not configured for this database node"))
	}

	if err := validateBackupOptions(req.Options); err != nil {
		return nil, apiErr(err)
	}

	instances := make([]*workflows.InstanceHost, len(node.HostIDs))
	for i, hostID := range node.HostIDs {
		instances[i] = &workflows.InstanceHost{
			InstanceID: database.InstanceIDFor(hostID, db.DatabaseID, node.Name),
			HostID:     hostID,
		}
	}
	t, err := s.workflowSvc.CreatePgBackRestBackup(ctx,
		db.DatabaseID,
		node.Name,
		false,
		instances,
		&pgbackrest.BackupOptions{
			Type:          pgbackrest.BackupType(req.Options.Type),
			Annotations:   req.Options.Annotations,
			BackupOptions: req.Options.BackupOptions,
		},
	)
	if err != nil {
		return nil, apiErr(fmt.Errorf("failed to initialize backup workflow: %w", err))
	}

	return &api.BackupDatabaseNodeResponse{
		Task: taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) SwitchoverDatabaseNode(ctx context.Context, req *api.SwitchoverDatabaseNodePayload) (*api.SwitchoverDatabaseNodeResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	if !hasPrimaryInstance(db.Instances) {
		return nil, ErrNoPrimaryInstance
	}

	if !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	node, err := db.Spec.Node(req.NodeName)
	if err != nil {
		return nil, apiErr(err)
	}

	instances := make([]*activities.InstanceHost, len(node.HostIDs))
	for i, hostID := range node.HostIDs {
		instances[i] = &activities.InstanceHost{
			InstanceID: database.InstanceIDFor(hostID, db.DatabaseID, node.Name),
			HostID:     hostID,
		}
	}

	input := &workflows.SwitchoverInput{
		DatabaseID: databaseID,
		NodeName:   req.NodeName,
		Instances:  instances,
	}

	if req.CandidateInstanceID != nil && string(*req.CandidateInstanceID) != "" {
		cand := string(*req.CandidateInstanceID)
		storedInst, err := s.dbSvc.GetInstance(ctx, databaseID, cand)
		if err != nil {
			return nil, apiErr(err)
		}

		if storedInst.NodeName != req.NodeName {
			return nil, makeInvalidInputErr(fmt.Errorf("candidate instance %s does not belong to node %s", cand, req.NodeName))
		}

		if storedInst.State != database.InstanceStateAvailable {
			return nil, makeInvalidInputErr(fmt.Errorf("candidate instance %s is not available (state=%s)", cand, storedInst.State))
		}

		input.CandidateInstanceID = cand
	}

	if req.ScheduledAt != nil && *req.ScheduledAt != "" {
		tm, err := time.Parse(time.RFC3339, *req.ScheduledAt)
		if err != nil {
			return nil, makeInvalidInputErr(fmt.Errorf("invalid scheduled_at value: %w", err))
		}
		now := time.Now().UTC()
		if !tm.After(now) {
			return nil, makeInvalidInputErr(fmt.Errorf("scheduled_at must be in the future"))
		}
		input.ScheduledAt = tm.UTC()

		s.logger.Debug().
			Str("database_id", databaseID).
			Str("scheduled_at", input.ScheduledAt.String()).
			Msg("parsed scheduled_at")
	}

	opts := task.TaskListOptions{
		Type:     task.TypeSwitchover,
		NodeName: string(req.NodeName),
		Statuses: []task.Status{
			task.StatusPending,
			task.StatusRunning,
			task.StatusCanceling,
		},
		Limit: 1,
	}

	activeTasks, err := s.taskSvc.GetTasks(ctx, task.ScopeDatabase, databaseID, opts)
	if err != nil {
		return nil, apiErr(err)
	}
	if len(activeTasks) > 0 {
		return nil, newAPIError(errOperationAlreadyInProgress, fmt.Sprintf("switchover already in progress for database %s node %s", databaseID, req.NodeName))
	}

	t, err := s.workflowSvc.SwitchoverDatabaseNode(ctx, input)
	if err != nil {
		return nil, apiErr(fmt.Errorf("failed to start switchover workflow: %w", err))
	}

	s.logger.Info().
		Str("database_id", databaseID).
		Str("node_name", req.NodeName).
		Str("task_id", t.TaskID.String()).
		Msg("switchover workflow initiated")

	return &api.SwitchoverDatabaseNodeResponse{
		Task: taskToAPI(t),
	}, nil
}

func (s *PostInitHandlers) FailoverDatabaseNode(ctx context.Context, req *api.FailoverDatabaseNodeRequest) (*api.FailoverDatabaseNodeResponse, error) {

	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	if !hasPrimaryInstance(db.Instances) {
		return nil, ErrNoPrimaryInstance
	}

	if !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	node, err := db.Spec.Node(req.NodeName)
	if err != nil {
		return nil, apiErr(err)
	}

	instances := make([]*activities.InstanceHost, len(node.HostIDs))
	for i, hostID := range node.HostIDs {
		instances[i] = &activities.InstanceHost{
			InstanceID: database.InstanceIDFor(hostID, db.DatabaseID, node.Name),
			HostID:     hostID,
		}
	}

	input := &workflows.FailoverInput{
		DatabaseID:     databaseID,
		NodeName:       req.NodeName,
		Instances:      instances,
		SkipValidation: req.SkipValidation,
	}

	if req.CandidateInstanceID != nil && string(*req.CandidateInstanceID) != "" {
		cand := string(*req.CandidateInstanceID)
		storedInst, err := s.dbSvc.GetInstance(ctx, databaseID, cand)
		if err != nil {
			return nil, apiErr(err)
		}

		if storedInst.NodeName != req.NodeName {
			return nil, makeInvalidInputErr(fmt.Errorf("candidate instance %s does not belong to node %s", cand, req.NodeName))
		}

		if storedInst.State != database.InstanceStateAvailable {
			return nil, makeInvalidInputErr(fmt.Errorf("candidate instance %s is not available (state=%s)", cand, storedInst.State))
		}

		input.CandidateInstanceID = cand
	}

	opts := task.TaskListOptions{
		Type:     task.TypeFailover,
		NodeName: string(req.NodeName),
		Statuses: []task.Status{
			task.StatusPending,
			task.StatusRunning,
			task.StatusCanceling,
		},
		Limit: 1,
	}

	activeTasks, err := s.taskSvc.GetTasks(ctx, task.ScopeDatabase, databaseID, opts)
	if err != nil {
		return nil, apiErr(err)
	}
	if len(activeTasks) > 0 {
		return nil, newAPIError(errOperationAlreadyInProgress, fmt.Sprintf("failover already in progress for database %s node %s", databaseID, req.NodeName))
	}

	t, err := s.workflowSvc.FailoverDatabaseNode(ctx, input)
	if err != nil {
		// map errors to API errors similar to other handlers, e.g. operation already in progress etc.
		return nil, apiErr(err)
	}

	resp := &api.FailoverDatabaseNodeResponse{
		Task: taskToAPI(t),
	}
	return resp, nil
}

func (s *PostInitHandlers) ListDatabaseTasks(ctx context.Context, req *api.ListDatabaseTasksPayload) (*api.ListDatabaseTasksResponse, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}

	options, err := taskListOptions(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	tasks, err := s.taskSvc.GetTasks(ctx, task.ScopeDatabase, databaseID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.ListDatabaseTasksResponse{
		Tasks: tasksToAPI(tasks),
	}, nil
}

func (s *PostInitHandlers) GetDatabaseTask(ctx context.Context, req *api.GetDatabaseTaskPayload) (*api.Task, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeDatabase, databaseID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskToAPI(t), nil
}

func (s *PostInitHandlers) GetDatabaseTaskLog(ctx context.Context, req *api.GetDatabaseTaskLogPayload) (*api.TaskLog, error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeDatabase, databaseID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}

	options, err := taskLogOptions(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	log, err := s.taskSvc.GetTaskLog(ctx, task.ScopeDatabase, databaseID, taskID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskLogToAPI(log, t.Status), nil
}

func (s *PostInitHandlers) RestoreDatabase(ctx context.Context, req *api.RestoreDatabasePayload) (res *api.RestoreDatabaseResponse, err error) {
	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, err
	}
	restoreConfig, err := apiToRestoreConfig(req.Request.RestoreConfig)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	if !req.Force && !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	targetNodes := req.Request.TargetNodes
	if len(targetNodes) == 0 {
		targetNodes = db.Spec.NodeNames()
	}

	err = db.Spec.ValidateNodeNames(targetNodes...)
	if err != nil {
		return nil, apiErr(err)
	}

	// Remove backup configuration from nodes that are being restored and
	// persist the updated spec.
	db.Spec.RemoveBackupConfigFrom(targetNodes...)

	err = s.dbSvc.PopulateSpecDefaults(ctx, db.Spec, db.Spec)
	if err != nil {
		return nil, api.MakeInvalidInput(fmt.Errorf("failed to validate database spec: %w", err))
	}

	db, err = s.dbSvc.UpdateDatabase(ctx, database.DatabaseStateRestoring, db.Spec)
	if err != nil {
		return nil, apiErr(err)
	}

	handleError := func(cause error) error {
		err := s.dbSvc.UpdateDatabaseState(ctx, db.DatabaseID, database.DatabaseStateRestoring, db.State)
		if err != nil {
			s.logger.Err(err).Msg("failed to roll back database state change")
		}
		return apiErr(cause)
	}

	t, nodeTasks, err := s.workflowSvc.PgBackRestRestore(ctx, db, targetNodes, restoreConfig)
	if err != nil {
		return nil, handleError(err)
	}

	return &api.RestoreDatabaseResponse{
		Database:  databaseToAPI(db),
		Task:      taskToAPI(t),
		NodeTasks: tasksToAPI(nodeTasks),
	}, nil
}

func (s *PostInitHandlers) GetVersion(context.Context) (res *api.VersionInfo, err error) {
	info, err := version.GetInfo()
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.VersionInfo{
		Version:      info.Version,
		Revision:     info.Revision,
		RevisionTime: info.RevisionTime,
		Arch:         info.Arch,
	}, nil
}

func (s *PostInitHandlers) InitCluster(ctx context.Context, req *api.InitClusterRequest) (*api.ClusterJoinToken, error) {
	return nil, ErrHostAlreadyInCluster
}

func (s *PostInitHandlers) JoinCluster(ctx context.Context, token *api.ClusterJoinToken) error {
	return ErrHostAlreadyInCluster
}

func (s *PostInitHandlers) RestartInstance(ctx context.Context, req *api.RestartInstancePayload) (*api.RestartInstanceResponse, error) {
	if req == nil {
		return nil, makeInvalidInputErr(errors.New("request cannot be nil"))
	}
	databaseID, instanceID := string(req.DatabaseID), string(req.InstanceID)
	storedInstance, err := s.dbSvc.GetInstance(ctx, databaseID, instanceID)
	if err != nil {
		return nil, apiErr(err)
	}
	if storedInstance.State != database.InstanceStateAvailable {
		return nil, makeInvalidInputErr(fmt.Errorf("instance %s is not restartable, it is in %s state",
			req.InstanceID, storedInstance.State))
	}
	input := &workflows.RestartInstanceInput{
		HostID:     storedInstance.HostID,
		DatabaseID: databaseID,
		InstanceID: instanceID,
	}

	if req.ScheduledAt != nil {
		scheduleTime, err := time.Parse(time.RFC3339, *req.ScheduledAt)
		if err != nil {
			return nil, fmt.Errorf("invalid scheduled_at value: %w", err)
		}
		input.ScheduledAt = scheduleTime
	}

	t, err := s.workflowSvc.RestartInstance(ctx, input)
	if err != nil {
		return nil, apiErr(fmt.Errorf("failed to start restart instance workflow: %w", err))
	}

	s.logger.Info().
		Str("database_id", string(req.DatabaseID)).
		Str("instance_id", string(req.InstanceID)).
		Str("task_id", t.TaskID.String()).
		Msg("restart instance workflow initiated")

	return &api.RestartInstanceResponse{Task: taskToAPI(t)}, nil
}

func (s *PostInitHandlers) StopInstance(ctx context.Context, req *api.StopInstancePayload) (*api.StopInstanceResponse, error) {
	if req == nil {
		return nil, makeInvalidInputErr(errors.New("request cannot be nil"))
	}

	databaseID := string(req.DatabaseID)
	instanceID := string(req.InstanceID)

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}
	if !req.Force && !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	storedInstance, err := s.dbSvc.GetInstance(ctx, databaseID, instanceID)
	if err != nil {
		return nil, apiErr(err)
	}

	if storedInstance.State != database.InstanceStateAvailable &&
		storedInstance.State != database.InstanceStateDegraded {
		return nil, apiErr(fmt.Errorf("instance %s is not stoppable, it is in %s state",
			req.InstanceID, storedInstance.State))
	}

	storedHost, err := s.hostSvc.GetHost(ctx, storedInstance.HostID)
	if err != nil {
		return nil, apiErr(err)
	}

	input := &workflows.StopInstanceInput{
		DatabaseID: databaseID,
		InstanceID: instanceID,
		HostID:     storedHost.ID,
		Cohort:     storedHost.Cohort,
	}

	t, err := s.workflowSvc.StopInstance(ctx, input)
	if err != nil {
		return nil, makeInvalidInputErr(fmt.Errorf("failed to start stop-instance workflow: %w", err))
	}

	s.logger.Info().
		Str("database_id", string(req.DatabaseID)).
		Str("instance_id", string(req.InstanceID)).
		Str("task_id", t.TaskID.String()).
		Msg("stop instance workflow initiated")

	return &api.StopInstanceResponse{Task: taskToAPI(t)}, nil
}

func (s *PostInitHandlers) StartInstance(ctx context.Context, req *api.StartInstancePayload) (*api.StartInstanceResponse, error) {
	if req == nil {
		return nil, makeInvalidInputErr(errors.New("request cannot be nil"))
	}

	databaseID := string(req.DatabaseID)
	instanceID := string(req.InstanceID)

	db, err := s.dbSvc.GetDatabase(ctx, databaseID)
	if err != nil {
		return nil, apiErr(err)
	}
	if !req.Force && !database.DatabaseStateModifiable(db.State) {
		return nil, ErrDatabaseNotModifiable
	}

	storedInstance, err := s.dbSvc.GetInstance(ctx, databaseID, instanceID)
	if err != nil {
		return nil, err
	}

	if storedInstance.State != database.InstanceStateUnknown && storedInstance.State != database.InstanceStateStopped {
		return nil, makeInvalidInputErr(fmt.Errorf("instance %s is not startable, it is in %s state",
			req.InstanceID, storedInstance.State))
	}

	storedHost, err := s.hostSvc.GetHost(ctx, storedInstance.HostID)
	if err != nil {
		return nil, apiErr(err)
	}

	input := &workflows.StartInstanceInput{
		DatabaseID: databaseID,
		InstanceID: instanceID,
		HostID:     storedHost.ID,
		Cohort:     storedHost.Cohort,
	}

	t, err := s.workflowSvc.StartInstance(ctx, input)
	if err != nil {
		return nil, apiErr(fmt.Errorf("failed to start start-instance workflow: %w", err))
	}

	s.logger.Info().
		Str("database_id", string(req.DatabaseID)).
		Str("instance_id", string(req.InstanceID)).
		Str("task_id", t.TaskID.String()).
		Msg("start instance workflow initiated")

	return &api.StartInstanceResponse{Task: taskToAPI(t)}, nil
}

func (s *PostInitHandlers) CancelDatabaseTask(ctx context.Context, req *api.CancelDatabaseTaskPayload) (*api.Task, error) {
	if req == nil {
		return nil, makeInvalidInputErr(errors.New("request cannot be nil"))
	}

	databaseID, err := dbIdentToString(req.DatabaseID)
	if err != nil {
		return nil, apiErr(err)
	}

	taskID, err := uuid.Parse(string(req.TaskID))
	if err != nil {
		return nil, makeInvalidInputErr(fmt.Errorf("invalid task ID: %w", err))
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeDatabase, databaseID, taskID)
	if err != nil {
		return nil, makeInvalidInputErr(fmt.Errorf("task is not associated with database "))
	}

	if t.Status != task.StatusPending && t.Status != task.StatusRunning {
		return nil, makeInvalidInputErr(fmt.Errorf("task must be running or pending to be cancelled"))
	}
	t, err = s.workflowSvc.CancelDatabaseTask(ctx, databaseID, taskID)
	if err != nil {
		return nil, apiErr(fmt.Errorf("failed to cancel task: %w", err))
	}
	s.logger.Info().
		Str("database_id", databaseID).
		Str("task_id", taskID.String()).
		Msg("task cancellation initiated")

	return taskToAPI(t), nil
}

func IsNodeAvailable(db *database.Database, nodeName string) (bool, error) {
	found := false
	for _, instance := range db.Instances {
		if instance.NodeName != nodeName {
			continue
		}
		found = true
		if IsInstanceAvailable(instance) && instance.Status.IsPrimary() {
			return true, nil
		}
	}
	if !found {
		return false, makeInvalidInputErr(fmt.Errorf("node %s not found", nodeName))
	}
	return false, makeInvalidInputErr(fmt.Errorf(
		"node %s has no available primary instance", nodeName))
}

func IsInstanceAvailable(inst *database.Instance) bool {
	switch inst.State {
	case database.InstanceStateAvailable:
		return true
	default:
		// All other states are considered unavailable, including
		// InstanceStateUnknown and InstanceStateStopped.
		return false
	}
}

func hasPrimaryInstance(instances []*database.Instance) bool {
	for _, inst := range instances {
		if IsInstanceAvailable(inst) && inst.Status.IsPrimary() {
			return true
		}
	}
	return false
}

func (s *PostInitHandlers) ListHostTasks(ctx context.Context, req *api.ListHostTasksPayload) (*api.ListHostTasksResponse, error) {
	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, err
	}

	options, err := taskListOptionsFromHost(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	tasks, err := s.taskSvc.GetTasks(ctx, task.ScopeHost, hostID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.ListHostTasksResponse{
		Tasks: tasksToAPI(tasks),
	}, nil
}

func (s *PostInitHandlers) GetHostTask(ctx context.Context, req *api.GetHostTaskPayload) (*api.Task, error) {
	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, err
	}
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeHost, hostID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskToAPI(t), nil
}

func (s *PostInitHandlers) GetHostTaskLog(ctx context.Context, req *api.GetHostTaskLogPayload) (*api.TaskLog, error) {
	hostID, err := hostIdentToString(req.HostID)
	if err != nil {
		return nil, err
	}
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		return nil, ErrInvalidTaskID
	}

	t, err := s.taskSvc.GetTask(ctx, task.ScopeHost, hostID, taskID)
	if err != nil {
		return nil, apiErr(err)
	}

	options, err := taskLogOptionsFromHost(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	log, err := s.taskSvc.GetTaskLog(ctx, task.ScopeHost, hostID, taskID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return taskLogToAPI(log, t.Status), nil
}

func (s *PostInitHandlers) ListTasks(ctx context.Context, req *api.ListTasksPayload) (*api.ListTasksResponse, error) {
	// Validation: entity_id requires scope
	if req.EntityID != nil && req.Scope == nil {
		return nil, makeInvalidInputErr(errors.New("entity_id requires scope to be set"))
	}

	scope, entityID, err := taskListOptionsFromGeneric(req)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	options, err := taskListOptionsFromParams(req.AfterTaskID, req.Limit, req.SortOrder)
	if err != nil {
		return nil, makeInvalidInputErr(err)
	}

	tasks, err := s.taskSvc.GetTasks(ctx, scope, entityID, options)
	if err != nil {
		return nil, apiErr(err)
	}

	return &api.ListTasksResponse{
		Tasks: tasksToAPI(tasks),
	}, nil
}
