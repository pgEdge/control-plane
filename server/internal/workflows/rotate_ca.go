package workflows

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/cschleiden/go-workflows/workflow"
	"github.com/google/uuid"

	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/workflows/activities"
)

// RotateCAWorkflowInstanceID is fixed so that only one rotation can run at a
// time.
const RotateCAWorkflowInstanceID = "rotate-ca"

type RotateCAInput struct {
	ClusterID string    `json:"cluster_id"`
	TaskID    uuid.UUID `json:"task_id"`
}

type RotateCAOutput struct{}

// RotateCA replaces the cluster's CA with a new one, in three rounds. Each
// round updates every host's certificates and then every database's.
//
//  1. Trust: both CAs are trusted. Each server restarts, one at a time, because
//     etcd only loads its trusted CAs at startup.
//  2. Reissue: the new CA reissues every certificate.
//  3. Complete: only the new CA is trusted. Each server restarts again so that
//     nothing still trusts the old CA.
//
// Every step is idempotent, so a failed rotation can be started again.
func (w *Workflows) RotateCA(ctx workflow.Context, input *RotateCAInput) (*RotateCAOutput, error) {
	logger := workflow.Logger(ctx)
	logger.Info("rotating CA")

	defer func() {
		if errors.Is(ctx.Err(), workflow.Canceled) {
			logger.Warn("workflow was canceled")
			cleanupCtx := workflow.NewDisconnectedContext(ctx)

			w.cancelTask(cleanupCtx, task.ScopeCluster, input.ClusterID, input.TaskID, logger)
		}
	}()

	handleError := func(cause error) error {
		logger.With("error", cause).Error("failed to rotate CA")

		updateTaskInput := &activities.UpdateTaskInput{
			Scope:         task.ScopeCluster,
			EntityID:      input.ClusterID,
			TaskID:        input.TaskID,
			UpdateOptions: task.UpdateFail(cause),
		}
		_ = w.updateTask(ctx, logger, updateTaskInput)

		return cause
	}

	logTaskEvent := func(entry task.LogEntry) {
		err := w.logTaskEvent(ctx, task.ScopeCluster, input.ClusterID, input.TaskID, entry)
		if err != nil {
			logger.With("error", err).Error("failed to log task event")
		}
	}

	updateTaskInput := &activities.UpdateTaskInput{
		Scope:         task.ScopeCluster,
		EntityID:      input.ClusterID,
		TaskID:        input.TaskID,
		UpdateOptions: task.UpdateStart(),
	}
	if err := w.updateTask(ctx, logger, updateTaskInput); err != nil {
		return nil, handleError(err)
	}

	rounds := []struct {
		step    activities.CARotationStep
		message string
		restart bool
	}{
		{activities.CARotationStepBegin, "trusting the new CA alongside the current CA", true},
		{activities.CARotationStepReissue, "reissuing certificates from the new CA", false},
		{activities.CARotationStepComplete, "removing the old CA", true},
	}
	for _, round := range rounds {
		logTaskEvent(task.LogEntry{Message: round.message})

		err := w.rotateCARound(ctx, logger, logTaskEvent, input.TaskID, round.step, round.restart)
		if err != nil {
			return nil, handleError(err)
		}
	}

	logTaskEvent(task.LogEntry{Message: "successfully rotated CA"})

	updateTaskInput = &activities.UpdateTaskInput{
		Scope:         task.ScopeCluster,
		EntityID:      input.ClusterID,
		TaskID:        input.TaskID,
		UpdateOptions: task.UpdateComplete(),
	}
	if err := w.updateTask(ctx, logger, updateTaskInput); err != nil {
		return nil, handleError(err)
	}

	logger.Info("successfully rotated CA")

	return &RotateCAOutput{}, nil
}

func (w *Workflows) rotateCARound(
	ctx workflow.Context,
	logger *slog.Logger,
	logTaskEvent func(task.LogEntry),
	taskID uuid.UUID,
	step activities.CARotationStep,
	restart bool,
) error {
	// Hosts are listed in each round so that a host that joins during the
	// rotation is included.
	ready, err := w.Activities.
		ExecuteCheckRotationReady(ctx, &activities.CheckRotationReadyInput{}).
		Get(ctx)
	if err != nil {
		return err
	}

	_, err = w.Activities.
		ExecuteAdvanceCARotation(ctx, &activities.AdvanceCARotationInput{Step: step}).
		Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to advance CA rotation: %w", err)
	}

	if restart {
		// One host at a time, so that etcd keeps its quorum.
		for _, hostID := range ready.HostIDs {
			if err := w.refreshAndRestartHost(ctx, logTaskEvent, hostID); err != nil {
				return err
			}
		}
	} else {
		futures := make([]workflow.Future[*activities.RefreshHostCertificatesOutput], len(ready.HostIDs))
		for i, hostID := range ready.HostIDs {
			futures[i] = w.Activities.ExecuteRefreshHostCertificates(ctx, &activities.RefreshHostCertificatesInput{
				HostID: hostID,
			})
		}
		var errs []error
		for i, future := range futures {
			if _, err := future.Get(ctx); err != nil {
				errs = append(errs, fmt.Errorf("host %s: %w", ready.HostIDs[i], err))
			}
		}
		if err := errors.Join(errs...); err != nil {
			return fmt.Errorf("failed to refresh host certificates: %w", err)
		}
	}

	prepared, err := w.Activities.
		ExecutePrepareDatabaseUpdates(ctx, &activities.PrepareDatabaseUpdatesInput{ParentTaskID: taskID}).
		Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to prepare database updates: %w", err)
	}
	if len(prepared.Updates) == 0 {
		return nil
	}

	inputs := make([]*UpdateDatabaseInput, len(prepared.Updates))
	for i, update := range prepared.Updates {
		inputs[i] = &UpdateDatabaseInput{
			TaskID:    update.TaskID,
			Spec:      update.Spec,
			Variables: update.Variables,
		}
	}
	return w.updateDatabases(ctx, logger, logTaskEvent, inputs)
}

func (w *Workflows) refreshAndRestartHost(
	ctx workflow.Context,
	logTaskEvent func(task.LogEntry),
	hostID string,
) error {
	refreshed, err := w.Activities.
		ExecuteRefreshHostCertificates(ctx, &activities.RefreshHostCertificatesInput{HostID: hostID}).
		Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to refresh certificates on host '%s': %w", hostID, err)
	}
	if !refreshed.RestartRequired {
		// The host already restarted with this CA bundle, e.g. in an earlier
		// attempt at this rotation.
		return nil
	}

	logTaskEvent(task.LogEntry{
		Message: fmt.Sprintf("restarting host '%s' to load the CA bundle", hostID),
	})

	restarted, err := w.Activities.
		ExecuteRestartHost(ctx, &activities.RestartHostInput{HostID: hostID}).
		Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to restart host '%s': %w", hostID, err)
	}
	_, err = w.Activities.
		ExecuteWaitForHostRestart(ctx, &activities.WaitForHostRestartInput{
			HostID:      hostID,
			RequestedAt: restarted.RequestedAt,
		}).
		Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to wait for host '%s' to restart: %w", hostID, err)
	}

	logTaskEvent(task.LogEntry{
		Message: fmt.Sprintf("host '%s' restarted", hostID),
	})

	return nil
}
