package database_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/database"
)

func TestService_MarkDatabaseModifying(t *testing.T) {
	t.Run("returns the current spec and the state it replaced", func(t *testing.T) {
		svc := newTestService(t, &stubOrchestrator{})
		ctx := t.Context()
		dbID := seedDatabase(t, svc, "17.9")
		require.NoError(t, svc.UpdateDatabaseState(ctx, dbID, database.DatabaseStateAvailable, database.DatabaseStateFailed))

		db, prevState, err := svc.MarkDatabaseModifying(ctx, dbID)
		require.NoError(t, err)
		assert.Equal(t, database.DatabaseStateFailed, prevState)
		assert.Equal(t, database.DatabaseStateModifying, db.State)
		assert.Equal(t, "17.9", db.Spec.PostgresVersion)

		// The returned state can be restored.
		require.NoError(t, svc.UpdateDatabaseState(ctx, dbID, database.DatabaseStateModifying, prevState))
		stored, err := svc.GetDatabase(ctx, dbID)
		require.NoError(t, err)
		assert.Equal(t, database.DatabaseStateFailed, stored.RawState)
	})

	t.Run("returns ErrDatabaseNotModifiable when not in modifiable state", func(t *testing.T) {
		svc := newTestService(t, &stubOrchestrator{})
		ctx := t.Context()
		dbID := seedDatabase(t, svc, "17.9")
		require.NoError(t, svc.UpdateDatabaseState(ctx, dbID, database.DatabaseStateAvailable, database.DatabaseStateModifying))

		_, _, err := svc.MarkDatabaseModifying(ctx, dbID)
		assert.ErrorIs(t, err, database.ErrDatabaseNotModifiable)
	})

	t.Run("returns ErrDatabaseNotFound for unknown id", func(t *testing.T) {
		svc := newTestService(t, &stubOrchestrator{})

		_, _, err := svc.MarkDatabaseModifying(t.Context(), "no-such-db")
		assert.ErrorIs(t, err, database.ErrDatabaseNotFound)
	})
}
