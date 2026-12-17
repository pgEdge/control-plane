package activities

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cschleiden/go-workflows/activity"
	"github.com/cschleiden/go-workflows/workflow"
	"github.com/google/uuid"
	"github.com/samber/do"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/etcd"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/resource"
	"github.com/pgEdge/control-plane/server/internal/restart"
	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/utils"
)

// restartDelay gives the activity that requests a restart time to report its
// result before the server shuts down.
const restartDelay = 2 * time.Second

func (a *Activities) localActivityOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		Queue: utils.HostQueue(a.Config.HostID),
		RetryOptions: workflow.RetryOptions{
			MaxAttempts: 1,
		},
	}
}

type CheckRotationReadyInput struct{}

type CheckRotationReadyOutput struct {
	HostIDs []string `json:"host_ids"`
}

func (a *Activities) ExecuteCheckRotationReady(
	ctx workflow.Context,
	input *CheckRotationReadyInput,
) workflow.Future[*CheckRotationReadyOutput] {
	return workflow.ExecuteActivity[*CheckRotationReadyOutput](ctx, a.localActivityOptions(), a.CheckRotationReady, input)
}

// CheckRotationReady returns every host, and fails unless each can take part
// in a CA rotation.
func (a *Activities) CheckRotationReady(ctx context.Context, _ *CheckRotationReadyInput) (*CheckRotationReadyOutput, error) {
	hostSvc, err := do.Invoke[*host.Service](a.Injector)
	if err != nil {
		return nil, err
	}
	hosts, err := hostSvc.CheckRotationReady(ctx)
	if err != nil {
		return nil, err
	}
	hostIDs := make([]string, len(hosts))
	for i, h := range hosts {
		hostIDs[i] = h.ID
	}
	return &CheckRotationReadyOutput{HostIDs: hostIDs}, nil
}

type CARotationStep string

const (
	CARotationStepBegin    CARotationStep = "begin"
	CARotationStepReissue  CARotationStep = "reissue"
	CARotationStepComplete CARotationStep = "complete"
)

type AdvanceCARotationInput struct {
	Step CARotationStep `json:"step"`
}

type AdvanceCARotationOutput struct{}

func (a *Activities) ExecuteAdvanceCARotation(
	ctx workflow.Context,
	input *AdvanceCARotationInput,
) workflow.Future[*AdvanceCARotationOutput] {
	return workflow.ExecuteActivity[*AdvanceCARotationOutput](ctx, a.localActivityOptions(), a.AdvanceCARotation, input)
}

// AdvanceCARotation moves the stored CA rotation to the given step. Each step
// is idempotent, so a retried rotation can repeat steps that already ran.
func (a *Activities) AdvanceCARotation(ctx context.Context, input *AdvanceCARotationInput) (*AdvanceCARotationOutput, error) {
	if input == nil {
		return nil, errors.New("input is nil")
	}
	certSvc, err := do.Invoke[*certificates.Service](a.Injector)
	if err != nil {
		return nil, err
	}

	switch input.Step {
	case CARotationStepBegin:
		err = certSvc.BeginRotation(ctx)
	case CARotationStepReissue:
		err = certSvc.BeginReissue(ctx)
	case CARotationStepComplete:
		err = certSvc.CompleteRotation(ctx)
	default:
		err = fmt.Errorf("unknown CA rotation step %q", input.Step)
	}
	if err != nil {
		return nil, err
	}
	return &AdvanceCARotationOutput{}, nil
}

type RefreshHostCertificatesInput struct {
	HostID string `json:"host_id"`
}

type RefreshHostCertificatesOutput struct {
	// RestartRequired is true if the server hasn't loaded the CA bundle.
	RestartRequired bool `json:"restart_required"`
}

func (a *Activities) ExecuteRefreshHostCertificates(
	ctx workflow.Context,
	input *RefreshHostCertificatesInput,
) workflow.Future[*RefreshHostCertificatesOutput] {
	options := workflow.ActivityOptions{
		Queue: utils.HostQueue(input.HostID),
		RetryOptions: workflow.RetryOptions{
			MaxAttempts: 1,
		},
	}
	return workflow.ExecuteActivity[*RefreshHostCertificatesOutput](ctx, options, a.RefreshHostCertificates, input)
}

// RefreshHostCertificates reloads this server's CAs and rewrites its etcd
// certificates.
func (a *Activities) RefreshHostCertificates(ctx context.Context, input *RefreshHostCertificatesInput) (*RefreshHostCertificatesOutput, error) {
	logger := activity.Logger(ctx).With("host_id", a.Config.HostID)

	certSvc, err := do.Invoke[*certificates.Service](a.Injector)
	if err != nil {
		return nil, err
	}
	if err := certSvc.Reload(ctx); err != nil {
		return nil, err
	}
	etcdSvc, err := do.Invoke[etcd.Etcd](a.Injector)
	if err != nil {
		return nil, err
	}
	restartRequired, err := etcdSvc.WriteHostCertificates(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to write host certificates: %w", err)
	}

	logger.Info("refreshed host certificates", "restart_required", restartRequired)

	return &RefreshHostCertificatesOutput{RestartRequired: restartRequired}, nil
}

type RestartHostInput struct {
	HostID string `json:"host_id"`
	// Deadline is when the workflow stops waiting for this activity. After
	// it, the activity fails without restarting the host, because the
	// workflow has already given up on it.
	Deadline time.Time `json:"deadline"`
}

var errRestartExpired = errors.New("restart request expired")

type RestartHostOutput struct {
	RequestedAt time.Time `json:"requested_at"`
}

func (a *Activities) ExecuteRestartHost(
	ctx workflow.Context,
	input *RestartHostInput,
) workflow.Future[*RestartHostOutput] {
	options := workflow.ActivityOptions{
		Queue: utils.HostQueue(input.HostID),
		RetryOptions: workflow.RetryOptions{
			MaxAttempts: 1,
		},
	}
	return workflow.ExecuteActivity[*RestartHostOutput](ctx, options, a.RestartHost, input)
}

// RestartHost makes this server restart in place shortly after the activity
// returns. It does nothing if its deadline has passed. The deadline comes from another host's
// clock, but it's minutes away, so ordinary clock skew doesn't matter.
func (a *Activities) RestartHost(ctx context.Context, input *RestartHostInput) (*RestartHostOutput, error) {
	if input == nil {
		return nil, errors.New("input is nil")
	}
	if !input.Deadline.IsZero() && time.Now().After(input.Deadline) {
		return nil, fmt.Errorf("%w: deadline was %s", errRestartExpired, input.Deadline.Format(time.RFC3339))
	}
	restarter, err := do.Invoke[*restart.Requester](a.Injector)
	if err != nil {
		return nil, err
	}
	requestedAt := time.Now()
	restarter.Request(restartDelay)

	activity.Logger(ctx).Info("requested server restart", "host_id", a.Config.HostID)

	return &RestartHostOutput{RequestedAt: requestedAt}, nil
}

type WaitForHostRestartInput struct {
	HostID      string    `json:"host_id"`
	RequestedAt time.Time `json:"requested_at"`
}

type WaitForHostRestartOutput struct{}

var errHostNotRestarted = errors.New("server has not restarted yet")

func (a *Activities) ExecuteWaitForHostRestart(
	ctx workflow.Context,
	input *WaitForHostRestartInput,
) workflow.Future[*WaitForHostRestartOutput] {
	options := workflow.ActivityOptions{
		Queue: utils.HostQueue(input.HostID),
		// The server that requested the restart can pick this up before it
		// shuts down, so it fails until the new server picks it up.
		RetryOptions: workflow.RetryOptions{
			MaxAttempts:        120,
			FirstRetryInterval: 5 * time.Second,
			BackoffCoefficient: 1,
		},
	}
	return workflow.ExecuteActivity[*WaitForHostRestartOutput](ctx, options, a.WaitForHostRestart, input)
}

// WaitForHostRestart succeeds once it runs on a server that started after the
// restart was requested. Both times come from the same host's clock.
func (a *Activities) WaitForHostRestart(_ context.Context, input *WaitForHostRestartInput) (*WaitForHostRestartOutput, error) {
	if input == nil {
		return nil, errors.New("input is nil")
	}
	if !restart.StartedAt().After(input.RequestedAt) {
		return nil, errHostNotRestarted
	}
	return &WaitForHostRestartOutput{}, nil
}

type PrepareDatabaseUpdatesInput struct {
	ParentTaskID uuid.UUID `json:"parent_task_id"`
}

type DatabaseUpdate struct {
	TaskID    uuid.UUID          `json:"task_id"`
	Spec      *database.Spec     `json:"spec"`
	Variables resource.Variables `json:"variables"`
}

type PrepareDatabaseUpdatesOutput struct {
	Updates []*DatabaseUpdate `json:"updates"`
}

func (a *Activities) ExecutePrepareDatabaseUpdates(
	ctx workflow.Context,
	input *PrepareDatabaseUpdatesInput,
) workflow.Future[*PrepareDatabaseUpdatesOutput] {
	return workflow.ExecuteActivity[*PrepareDatabaseUpdatesOutput](ctx, a.localActivityOptions(), a.PrepareDatabaseUpdates, input)
}

// PrepareDatabaseUpdates marks every database as modifying and creates an
// update task for each, so that they can be updated with their current specs.
// It fails without changing anything if any database isn't modifiable, because
// skipping a database could leave it unable to reach etcd once the old CA is
// removed.
func (a *Activities) PrepareDatabaseUpdates(ctx context.Context, input *PrepareDatabaseUpdatesInput) (*PrepareDatabaseUpdatesOutput, error) {
	if input == nil {
		return nil, errors.New("input is nil")
	}

	dbs, err := a.DatabaseService.GetDatabases(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get databases: %w", err)
	}
	var notModifiable []error
	for _, db := range dbs {
		// Checked here, rather than by the update workflow, so that a
		// database without a spec fails the rotation before any database is
		// marked as modifying.
		if db.Spec == nil {
			return nil, fmt.Errorf("database '%s' has no spec", db.DatabaseID)
		}
		if !database.DatabaseStateModifiable(db.RawState) {
			notModifiable = append(notModifiable, fmt.Errorf("database '%s' is %s", db.DatabaseID, db.RawState))
		}
	}
	if err := errors.Join(notModifiable...); err != nil {
		return nil, fmt.Errorf("%w: %w", database.ErrDatabaseNotModifiable, err)
	}

	updates := make([]*DatabaseUpdate, 0, len(dbs))
	prepared := make([]preparedDatabase, 0, len(dbs))
	for _, db := range dbs {
		update, prevState, err := a.prepareDatabaseUpdate(ctx, db, input.ParentTaskID)
		if err != nil {
			a.releaseDatabaseUpdates(ctx, prepared)
			return nil, err
		}
		updates = append(updates, update)
		prepared = append(prepared, preparedDatabase{
			databaseID: db.DatabaseID,
			prevState:  prevState,
			taskID:     update.TaskID,
		})
	}

	return &PrepareDatabaseUpdatesOutput{Updates: updates}, nil
}

// preparedDatabase records what prepareDatabaseUpdate changed, so that
// releaseDatabaseUpdates can undo it.
type preparedDatabase struct {
	databaseID string
	prevState  database.DatabaseState
	taskID     uuid.UUID
}

// prepareDatabaseUpdate marks the database as modifying and creates its update
// task. It returns the state the database was in, for releaseDatabaseUpdates.
func (a *Activities) prepareDatabaseUpdate(ctx context.Context, db *database.Database, parentTaskID uuid.UUID) (*DatabaseUpdate, database.DatabaseState, error) {
	// The current spec and state are used, rather than db's, so that an
	// update that completed after the databases were listed isn't undone.
	updated, prevState, err := a.DatabaseService.MarkDatabaseModifying(ctx, db.DatabaseID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to mark database '%s' as modifying: %w", db.DatabaseID, err)
	}
	t, err := a.TaskSvc.CreateTask(ctx, task.Options{
		Scope:      task.ScopeDatabase,
		DatabaseID: db.DatabaseID,
		Type:       task.TypeUpdate,
		ParentID:   parentTaskID,
	})
	if err != nil {
		if stateErr := a.DatabaseService.UpdateDatabaseState(ctx, db.DatabaseID, database.DatabaseStateModifying, prevState); stateErr != nil {
			err = errors.Join(err, stateErr)
		}
		return nil, "", fmt.Errorf("failed to create update task for database '%s': %w", db.DatabaseID, err)
	}
	return &DatabaseUpdate{
		TaskID:    t.TaskID,
		Spec:      updated.Spec,
		Variables: updated.Variables(),
	}, prevState, nil
}

// releaseDatabaseUpdates undoes prepareDatabaseUpdate for each database, so
// that a failed rotation doesn't leave databases unmodifiable.
func (a *Activities) releaseDatabaseUpdates(ctx context.Context, prepared []preparedDatabase) {
	logger := activity.Logger(ctx)
	for _, p := range prepared {
		if err := a.DatabaseService.UpdateDatabaseState(ctx, p.databaseID, database.DatabaseStateModifying, p.prevState); err != nil {
			logger.Error("failed to restore database state", "database_id", p.databaseID, "error", err)
		}
		if err := a.TaskSvc.DeleteTask(ctx, task.ScopeDatabase, p.databaseID, p.taskID); err != nil {
			logger.Error("failed to delete database update task", "database_id", p.databaseID, "error", err)
		}
	}
}
