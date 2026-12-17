package activities_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/workflows/activities"
)

// A restart request that's picked up after the workflow stopped waiting for it
// must not restart the host.
func TestRestartHostPastDeadline(t *testing.T) {
	a := &activities.Activities{}
	deadline := time.Now().Add(-time.Minute)

	_, err := a.RestartHost(context.Background(), &activities.RestartHostInput{
		HostID:   "host-1",
		Deadline: deadline,
	})
	require.Error(t, err)
	assert.EqualError(t, err, "restart request expired: deadline was "+deadline.Format(time.RFC3339))
}
