package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/election"
	"github.com/pgEdge/control-plane/server/internal/storage/storagetest"
	"github.com/pgEdge/control-plane/server/internal/testutils"
)

type ctxRecorder struct {
	errs chan error
}

func (r *ctxRecorder) Execute(ctx context.Context, _ string, _ map[string]any) error {
	r.errs <- ctx.Err()
	return nil
}

// Jobs are registered from a resource activity, and the activity's context is
// canceled as soon as the activity returns. The job must still run after that.
func TestRegisterJobOutlivesCallerContext(t *testing.T) {
	client := storagetest.NewEtcdTestServer(t).Client(t)
	root := uuid.NewString()
	loggerFactory := testutils.LoggerFactory(t)

	electionSvc := election.NewService(election.NewElectionStore(client, root), loggerFactory)
	elector := NewElector(electionSvc.NewCandidate(electionName, "host-1", time.Second))
	executor := &ctxRecorder{errs: make(chan error, 1)}
	svc := NewService(loggerFactory, NewScheduledJobStore(client, root), executor, client, elector)

	require.NoError(t, svc.Start(t.Context()))
	t.Cleanup(func() {
		_ = svc.Shutdown()
		_ = elector.Shutdown()
	})

	// Store the job outside the watched prefix so that only RegisterJob can
	// register it. Otherwise the watch can register it first and the test
	// passes without the fix.
	svc.store = NewScheduledJobStore(client, uuid.NewString())

	ctx, cancel := context.WithCancel(t.Context())
	job := &StoredScheduledJob{
		ID:       "job-1",
		CronExpr: "0 0 1 1 *",
		Workflow: "workflow",
		ArgsJSON: map[string]any{},
	}
	require.NoError(t, svc.RegisterJob(ctx, job))
	cancel()

	require.NoError(t, svc.scheduler.RunByTag(job.ID))
	select {
	case err := <-executor.errs:
		assert.NoError(t, err, "job ran with a canceled context")
	case <-time.After(5 * time.Second):
		t.Fatal("job did not run")
	}
}
