package etcd_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/etcd"
	"github.com/pgEdge/control-plane/server/internal/storage/storagetest"
)

func TestJoinTokenAfterRotation(t *testing.T) {
	ctx := context.Background()
	server := storagetest.NewEtcdTestServer(t)
	store := certificates.NewStore(server.Client(t), uuid.NewString())

	rotator := certificates.NewService(store)
	require.NoError(t, rotator.Start(ctx))
	oldToken := rotator.JoinToken()

	// Another server that hasn't reloaded its CAs since the rotation began.
	stale := certificates.NewService(store)
	require.NoError(t, stale.Start(ctx))

	require.NoError(t, rotator.BeginRotation(ctx))
	require.NoError(t, rotator.BeginReissue(ctx))
	require.NoError(t, rotator.CompleteRotation(ctx))
	require.NoError(t, rotator.Reload(ctx))
	newToken := rotator.JoinToken()
	require.NotEqual(t, oldToken, newToken)
	require.Equal(t, oldToken, stale.JoinToken(), "the cache should be stale before the check")

	assert.ErrorIs(t, etcd.VerifyJoinToken(ctx, stale, oldToken), etcd.ErrInvalidJoinToken)
	assert.NoError(t, etcd.VerifyJoinToken(ctx, stale, newToken))

	token, err := etcd.JoinToken(ctx, stale)
	require.NoError(t, err)
	assert.Equal(t, newToken, token)
}
