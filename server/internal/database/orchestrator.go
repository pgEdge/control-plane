package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"

	"github.com/google/uuid"
	"github.com/pgEdge/control-plane/server/internal/ds"
	"github.com/pgEdge/control-plane/server/internal/pgbackrest"
	"github.com/pgEdge/control-plane/server/internal/postgres"
	"github.com/pgEdge/control-plane/server/internal/resource"
)

var ErrUpgradeNotAvailable = errors.New("upgrade not available")

const pgEdgeUser = "pgedge"

// ResourceTypeServiceInstance is the resource type identifier for service instances.
// This constant is defined here to avoid import cycles between the orchestrator
// and workflow packages.
const ResourceTypeServiceInstance = "swarm.service_instance"

type InstanceResources struct {
	Instance             *InstanceResource
	InstanceDependencies []*resource.ResourceData
	DatabaseDependencies []*resource.ResourceData
	NodeDependents       []*resource.ResourceData
}

func NewInstanceResources(
	instance *InstanceResource,
	instanceDependencies []resource.Resource,
	databaseDependencies []resource.Resource,
	nodeDependents []resource.Resource,
) (*InstanceResources, error) {
	inst := &InstanceResources{
		Instance: instance,
	}
	if err := inst.AddInstanceDependencies(instanceDependencies...); err != nil {
		return nil, err
	}
	if err := inst.AddDatabaseDependencies(databaseDependencies...); err != nil {
		return nil, err
	}
	if err := inst.AddNodeDependents(nodeDependents...); err != nil {
		return nil, err
	}

	return inst, nil
}

func (r *InstanceResources) DatabaseDependencyIdentifiers() []resource.Identifier {
	ids := make([]resource.Identifier, len(r.DatabaseDependencies))
	for i, dep := range r.DatabaseDependencies {
		ids[i] = dep.Identifier
	}

	return ids
}

func (r *InstanceResources) AddInstanceDependencies(resources ...resource.Resource) error {
	resourceDataSlice, err := resource.ToResourceDataSlice(resources...)
	if err != nil {
		return fmt.Errorf("failed to convert instance resources: %w", err)
	}
	r.InstanceDependencies = append(r.InstanceDependencies, resourceDataSlice...)

	return nil
}

func (r *InstanceResources) AddDatabaseDependencies(resources ...resource.Resource) error {
	databaseDataSlice, err := resource.ToResourceDataSlice(resources...)
	if err != nil {
		return fmt.Errorf("failed to convert database dependency resources: %w", err)
	}
	r.DatabaseDependencies = append(r.DatabaseDependencies, databaseDataSlice...)

	return nil
}

func (r *InstanceResources) AddNodeDependents(resources ...resource.Resource) error {
	nodeDataSlice, err := resource.ToResourceDataSlice(resources...)
	if err != nil {
		return fmt.Errorf("failed to convert node dependent resources: %w", err)
	}
	r.NodeDependents = append(r.NodeDependents, nodeDataSlice...)

	return nil
}

func (r *InstanceResources) InstanceID() string {
	return r.Instance.Spec.InstanceID
}

func (r *InstanceResources) DatabaseID() string {
	return r.Instance.Spec.DatabaseID
}

func (r *InstanceResources) HostID() string {
	return r.Instance.Spec.HostID
}

func (r *InstanceResources) DatabaseName() string {
	return r.Instance.Spec.DatabaseName
}

func (r *InstanceResources) NodeName() string {
	return r.Instance.Spec.NodeName
}

func (r *InstanceResources) InstanceState() (*resource.State, error) {
	state := resource.NewState()
	state.Add(r.InstanceDependencies...)

	if err := state.AddResource(r.Instance); err != nil {
		return nil, fmt.Errorf("failed to add instance to state: %w", err)
	}

	return state, nil
}

type ServiceInstanceResources struct {
	ServiceInstance *ServiceInstance
	Resources       []*resource.ResourceData
	// MonitorDependency is the resource that the service instance's monitor
	// depends on. Orchestrators that leave it nil get the swarm default.
	MonitorDependency *resource.Identifier
}

type ValidationResult struct {
	InstanceID string   `json:"instance_id"`
	HostID     string   `json:"host_id"`
	NodeName   string   `json:"node_name"`
	Valid      bool     `json:"valid"`
	Errors []string `json:"errors"`
}

type ConnectionInfo struct {
	AdminHost        string
	AdminPort        int
	PeerHost         string
	PeerPort         int
	PeerSSLCert      string
	PeerSSLKey       string
	PeerSSLRootCert  string
	PatroniPort      int
	ClientAddresses  []string
	ClientPort       int
	InstanceHostname string
}

func (c *ConnectionInfo) PatroniURL() *url.URL {
	return &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(c.AdminHost, strconv.Itoa(c.PatroniPort)),
	}
}

func (c *ConnectionInfo) AdminDSN(dbName string) *postgres.DSN {
	return &postgres.DSN{
		Hosts:           []string{c.AdminHost},
		Ports:           []int{c.AdminPort},
		DBName:          dbName,
		User:            pgEdgeUser,
		ApplicationName: "control-plane",
	}
}

type Orchestrator interface {
	GenerateInstanceResources(spec *InstanceSpec, scripts Scripts) (*InstanceResources, error)
	GenerateInstanceRestoreResources(spec *InstanceSpec, taskID uuid.UUID) (*InstanceResources, error)
	GenerateServiceInstanceResources(spec *ServiceInstanceSpec) (*ServiceInstanceResources, error)
	GetInstanceConnectionInfo(ctx context.Context,
		databaseID, instanceID string,
		postgresPort, patroniPort *int,
		pgEdgeVersion *ds.PgEdgeVersion) (*ConnectionInfo, error)
	GetServiceInstanceStatus(ctx context.Context, serviceInstanceID string) (*ServiceInstanceStatus, error)
	CreatePgBackRestBackup(ctx context.Context, w io.Writer, spec *InstanceSpec, options *pgbackrest.BackupOptions) error
	ExecuteInstanceCommand(ctx context.Context, w io.Writer, databaseID, instanceID string, args ...string) error
	ValidateInstanceSpecs(ctx context.Context, changes []*InstanceSpecChange) ([]*ValidationResult, error)
	// ValidateServiceSpecs checks that the given services can run on this
	// host. It returns the version that each valid service will run, keyed by
	// service ID, and one error message per service that can't run.
	ValidateServiceSpecs(ctx context.Context, services []*ServiceSpec) (map[string]string, []string)
	StopInstance(ctx context.Context, instanceID string) error
	StartInstance(ctx context.Context, instanceID string) error
	NodeDSN(ctx context.Context, rc *resource.Context, nodeName string, fromInstanceID string, dbName string) (*postgres.DSN, error)
	InstancePaths(pgVersion *ds.Version, instanceID string) (InstancePaths, error)
	// ReconcileInstanceSpec is called during spec reconciliation to allow the
	// orchestrator to update computed fields (e.g. resolved image) on the new
	// spec before it is persisted. old is nil when the instance is being created
	// for the first time.
	ReconcileInstanceSpec(old, new *InstanceSpec) error
	// ReconcileServiceInstanceSpec is called during service instance spec
	// reconciliation to resolve and pin the container image. old is nil when
	// the service instance is being created for the first time.
	ReconcileServiceInstanceSpec(old, new *ServiceInstanceSpec) error
	// AvailableUpgrades returns newer stable manifest entries in the same
	// (postgres_major, spock_major) bucket as current. Returns nil when
	// upgrade discovery is not applicable (e.g. systemd orchestrator).
	AvailableUpgrades(current *ds.PgEdgeVersion) []*AvailableUpgrade
	// FindUpgrade validates that targetImage is a stable upgrade from current
	// in the same (postgres_major, spock_major) bucket and strictly newer.
	// Returns the validated upgrade descriptor on success, or
	// ErrUpgradeNotAvailable (possibly wrapped) on any validation failure.
	FindUpgrade(current *ds.PgEdgeVersion, targetImage string) (*AvailableUpgrade, error)
	// ReloadServiceInstance makes a running service instance pick up its
	// updated configuration using the given mode. It is a no-op when the
	// service instance is not running yet, since it will read its current
	// configuration when it starts.
	ReloadServiceInstance(ctx context.Context, serviceInstanceID string, mode ReloadMode) error
}

// ReloadMode is how a service instance is made to pick up a configuration
// change.
type ReloadMode int

const (
	// ReloadModeRestart fully restarts the service instance.
	ReloadModeRestart ReloadMode = iota
	// ReloadModeSighup sends SIGHUP to the service process.
	ReloadModeSighup
	// ReloadModeSigusr1 sends SIGUSR1 to the service process. For PostgREST,
	// this reloads the schema cache.
	ReloadModeSigusr1
	// ReloadModeSigusr2 sends SIGUSR2 to the service process. For PostgREST,
	// this reloads the configuration file.
	ReloadModeSigusr2
)

func (m ReloadMode) String() string {
	switch m {
	case ReloadModeRestart:
		return "restart"
	case ReloadModeSighup:
		return "SIGHUP"
	case ReloadModeSigusr1:
		return "SIGUSR1"
	case ReloadModeSigusr2:
		return "SIGUSR2"
	default:
		return fmt.Sprintf("ReloadMode(%d)", int(m))
	}
}

// AvailableUpgrade describes a single candidate image upgrade available for a
// database running in the same (postgres_major, spock_major) bucket.
type AvailableUpgrade struct {
	PostgresVersion string `json:"postgres_version"`
	SpockVersion    string `json:"spock_version"`
	Image           string `json:"image"`
}
