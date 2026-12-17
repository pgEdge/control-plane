package workflows

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/cschleiden/go-workflows/workflow"
	"github.com/google/uuid"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/workflows/activities"
)

type RemoveHostInput struct {
	HostID               string                 `json:"host_id"`
	UpdateDatabaseInputs []*UpdateDatabaseInput `json:"update_database_inputs,omitempty"`
	TaskID               uuid.UUID              `json:"task_id"`
}

type RemoveHostOutput struct{}

func (w *Workflows) RemoveHost(ctx workflow.Context, input *RemoveHostInput) (*RemoveHostOutput, error) {
	logger := workflow.Logger(ctx).With(
		"host_id", input.HostID,
	)
	logger.Info("removing host")

	defer func() {
		if errors.Is(ctx.Err(), workflow.Canceled) {
			logger.Warn("workflow was canceled")
			cleanupCtx := workflow.NewDisconnectedContext(ctx)

			w.cancelTask(cleanupCtx, task.ScopeHost, input.HostID, input.TaskID, logger)
		}
	}()

	handleError := func(cause error) error {
		logger.With("error", cause).Error("failed to remove host")

		updateTaskInput := &activities.UpdateTaskInput{
			Scope:         task.ScopeHost,
			EntityID:      input.HostID,
			TaskID:        input.TaskID,
			UpdateOptions: task.UpdateFail(cause),
		}
		_ = w.updateTask(ctx, logger, updateTaskInput)

		return cause
	}

	// Curry w.logTaskEvent and treat logging errors as non-fatal
	logTaskEvent := func(entry task.LogEntry) {
		err := w.logTaskEvent(ctx,
			task.ScopeHost,
			input.HostID,
			input.TaskID,
			entry,
		)
		if err != nil {
			// These log messages are not critical to this process, so it's safe
			// to treat this error as non-fatal.
			logger.With("error", err).Error("failed to log task event")
		}
	}

	updateTaskInput := &activities.UpdateTaskInput{
		Scope:         task.ScopeHost,
		EntityID:      input.HostID,
		TaskID:        input.TaskID,
		UpdateOptions: task.UpdateStart(),
	}
	if err := w.updateTask(ctx, logger, updateTaskInput); err != nil {
		return nil, handleError(err)
	}

	// The host must be removed from Etcd before we update the databases so
	// that each instance's Patroni config is regenerated without the removed
	// Etcd server.
	logTaskEvent(task.LogEntry{
		Message: fmt.Sprintf("removing host '%s' from etcd", input.HostID),
	})

	etcdReq := activities.RemoveHostFromEtcdInput{
		HostID: input.HostID,
	}
	_, err := w.Activities.ExecuteRemoveHostFromEtcd(ctx, &etcdReq).Get(ctx)
	if err != nil {
		// The databases were already marked as modifying and their tasks were
		// created before this workflow started, so we need to release them.
		w.failDatabaseUpdates(ctx, logger, input.UpdateDatabaseInputs, err)
		return nil, handleError(err)
	}

	if len(input.UpdateDatabaseInputs) > 0 {
		err := w.updateDatabases(ctx, logger, logTaskEvent, input.UpdateDatabaseInputs)
		if err != nil {
			return nil, handleError(err)
		}
	}

	logTaskEvent(task.LogEntry{
		Message: fmt.Sprintf("removing host '%s'", input.HostID),
	})

	req := activities.RemoveHostInput{
		HostID: input.HostID,
	}
	_, err = w.Activities.ExecuteRemoveHost(ctx, &req).Get(ctx)
	if err != nil {
		return nil, handleError(err)
	}

	// Needs to come before the UpdateTaskInput or else clients will see the
	// task complete before the log entry is added.
	logTaskEvent(task.LogEntry{
		Message: fmt.Sprintf("successfully removed host '%s'", input.HostID),
	})

	updateTaskInput = &activities.UpdateTaskInput{
		Scope:         task.ScopeHost,
		EntityID:      input.HostID,
		TaskID:        input.TaskID,
		UpdateOptions: task.UpdateComplete(),
	}
	if err := w.updateTask(ctx, logger, updateTaskInput); err != nil {
		return nil, handleError(err)
	}

	logger.Info("successfully removed host")

	return &RemoveHostOutput{}, nil
}

// failDatabaseUpdates moves each database to the failed state and fails its
// pending update task. This mirrors the error handling in UpdateDatabase so
// that the databases are modifiable again. Errors are logged rather than
// returned so that the original cause is preserved.
func (w *Workflows) failDatabaseUpdates(ctx workflow.Context, logger *slog.Logger, inputs []*UpdateDatabaseInput, cause error) {
	for _, dbInput := range inputs {
		if dbInput.Spec == nil {
			continue
		}
		dbLogger := logger.With("database_id", dbInput.Spec.DatabaseID)

		updateStateInput := &activities.UpdateDbStateInput{
			DatabaseID: dbInput.Spec.DatabaseID,
			State:      database.DatabaseStateFailed,
		}
		_, err := w.Activities.ExecuteUpdateDbState(ctx, updateStateInput).Get(ctx)
		if err != nil {
			dbLogger.With("error", err).Error("failed to update database state")
		}

		updateTaskInput := &activities.UpdateTaskInput{
			Scope:         task.ScopeDatabase,
			EntityID:      dbInput.Spec.DatabaseID,
			TaskID:        dbInput.TaskID,
			UpdateOptions: task.UpdateFail(fmt.Errorf("failed to remove host from etcd: %w", cause)),
		}
		_ = w.updateTask(ctx, dbLogger, updateTaskInput)
	}
}

// updateDatabases runs an UpdateDatabase sub-workflow for each input and waits
// for all of them to finish.
func (w *Workflows) updateDatabases(ctx workflow.Context, logger *slog.Logger, logTaskEvent func(task.LogEntry), inputs []*UpdateDatabaseInput) error {
	logger.Info("starting database update workflows", "count", len(inputs))

	futures := make([]workflow.Future[*UpdateDatabaseOutput], len(inputs))
	for i, dbInput := range inputs {
		if dbInput.Spec == nil {
			return fmt.Errorf("update database input at index %d has nil spec", i)
		}
		logger.Info("creating update database sub-workflow", "database_id", dbInput.Spec.DatabaseID)

		logTaskEvent(task.LogEntry{
			Message: fmt.Sprintf("updating database '%s'", dbInput.Spec.DatabaseID),
		})

		futures[i] = workflow.CreateSubWorkflowInstance[*UpdateDatabaseOutput](
			ctx,
			workflow.SubWorkflowOptions{},
			w.UpdateDatabase,
			dbInput,
		)
	}

	var errs []error
	for i, future := range futures {
		_, err := future.Get(ctx)
		if err != nil {
			dbID := inputs[i].Spec.DatabaseID

			logTaskEvent(task.LogEntry{
				Message: fmt.Sprintf("failed to update database '%s'", dbID),
				Fields: map[string]any{
					"error": err.Error(),
				},
			})

			logger.With("error", err, "database_id", dbID).Error("database update sub-workflow failed")
			errs = append(errs, fmt.Errorf("database %s: %w", dbID, err))
			continue
		}

		logTaskEvent(task.LogEntry{
			Message: fmt.Sprintf("successfully updated database '%s'", inputs[i].Spec.DatabaseID),
		})
	}

	if err := errors.Join(errs...); err != nil {
		logger.Info("some database update workflows failed", "failed_count", len(errs), "total_count", len(inputs))
		return err
	}

	logger.Info("all database update workflows completed successfully")

	return nil
}
