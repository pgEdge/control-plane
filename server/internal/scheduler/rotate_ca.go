package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/cluster"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/workflows"
)

const CertificateRotationJobID = "certificate-rotation"

// CertificateRotationJob checks whether the CA needs rotating on the given cron
// schedule.
func CertificateRotationJob(cronExpr string) *StoredScheduledJob {
	return &StoredScheduledJob{
		ID:       CertificateRotationJobID,
		CronExpr: cronExpr,
		Workflow: WorkflowRotateCA,
		ArgsJSON: map[string]any{},
	}
}

type caRotationDeps struct {
	certs interface {
		CARotationStatus(ctx context.Context, now time.Time) (certificates.RotationStatus, error)
	}
	hosts interface {
		CheckRotationReady(ctx context.Context) ([]*host.Host, error)
	}
	databases interface {
		GetDatabases(ctx context.Context) ([]*database.Database, error)
	}
	clusters interface {
		Get(ctx context.Context) (*cluster.StoredCluster, error)
	}
	workflows interface {
		RotateCA(ctx context.Context, clusterID string) (*task.Task, error)
	}
}

// rotateCAIfNeeded starts a CA rotation when the CA needs one. Conditions that
// clear up on their own, such as an unreachable host or a partial upgrade,
// skip this run without an error. The job first triggers with half the CA's
// lifetime left, so there's plenty of time for a later run to succeed. Once
// little time is left, a rotation that can't start is logged as an error.
func rotateCAIfNeeded(ctx context.Context, logger zerolog.Logger, deps caRotationDeps, now time.Time) error {
	status, err := deps.certs.CARotationStatus(ctx, now)
	if err != nil {
		return fmt.Errorf("failed to check CA: %w", err)
	}
	if !status.NeedsRotation {
		logger.Debug().Msg("CA does not need rotation")
		return nil
	}

	// blocked logs that the rotation can't start this run, at the given level
	// unless the CA is close to expiring.
	blocked := func(level zerolog.Level) *zerolog.Event {
		if status.Urgent(now) {
			level = zerolog.ErrorLevel
		}
		return logger.WithLevel(level).Time("ca_expires_at", status.NotAfter)
	}

	_, err = deps.hosts.CheckRotationReady(ctx)
	if errors.Is(err, host.ErrHostUnreachable) || errors.Is(err, host.ErrPartiallyUpgraded) {
		blocked(zerolog.WarnLevel).Err(err).Msg("CA needs rotation, but skipping until every host is reachable and upgraded")
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to check hosts: %w", err)
	}

	dbs, err := deps.databases.GetDatabases(ctx)
	if err != nil {
		return err
	}
	for _, db := range dbs {
		if !database.DatabaseStateModifiable(db.RawState) {
			blocked(zerolog.WarnLevel).
				Str("database_id", db.DatabaseID).
				Str("state", string(db.RawState)).
				Msg("CA needs rotation, but skipping until every database is modifiable")
			return nil
		}
	}

	stored, err := deps.clusters.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get cluster: %w", err)
	}
	t, err := deps.workflows.RotateCA(ctx, stored.ID)
	if errors.Is(err, workflows.ErrDuplicateWorkflow) {
		// A rotation that's still running near the CA's expiry may be stuck.
		blocked(zerolog.InfoLevel).Msg("CA rotation is already in progress")
		return nil
	} else if err != nil {
		return err
	}

	logger.Info().Stringer("task_id", t.TaskID).Msg("started CA rotation")
	return nil
}
