package election

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/storage"
	"github.com/pgEdge/control-plane/server/internal/storage/storagetest"
	"github.com/pgEdge/control-plane/server/internal/testutils"
)

func TestCandidateRecovery(t *testing.T) {
	server := storagetest.NewEtcdTestServer(t)
	store := NewElectionStore(server.Client(t), uuid.NewString())

	// The TTL is long enough that the candidate's own ticker doesn't run
	// during the test.
	newCandidate := func(t *testing.T) *Candidate {
		c := NewCandidate(store, testutils.LoggerFactory(t), Name(uuid.NewString()), "host-1", time.Minute, nil)
		require.NoError(t, c.Start(t.Context()))
		t.Cleanup(func() {
			c.Stop(context.Background())
		})
		require.True(t, c.IsLeader())
		return c
	}

	t.Run("leads again once its claim is renewed", func(t *testing.T) {
		c := newCandidate(t)

		// Simulates stepping down after a failed renewal while the claim is
		// still held.
		c.isLeader.Store(false)

		c.lockAndCheckClaim(t.Context())
		assert.True(t, c.IsLeader())
	})

	t.Run("stays stepped down when another candidate holds the claim", func(t *testing.T) {
		ctx := t.Context()
		c := newCandidate(t)

		curr, err := store.GetByKey(c.electionName).Exec(ctx)
		require.NoError(t, err)
		curr.LeaderID = "host-2"
		require.NoError(t, store.Update(curr).WithTTL(time.Minute).Exec(ctx))

		c.lockAndCheckClaim(ctx)
		assert.False(t, c.IsLeader())
	})

	t.Run("releases a claim it holds after stepping down", func(t *testing.T) {
		ctx := t.Context()
		c := newCandidate(t)

		// Simulates stepping down after a failed renewal while the claim is
		// still held.
		c.isLeader.Store(false)

		require.NoError(t, c.Stop(ctx))
		_, err := store.GetByKey(c.electionName).Exec(ctx)
		assert.ErrorIs(t, err, storage.ErrNotFound)
	})
}
