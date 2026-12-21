package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckRotationReady(t *testing.T) {
	newHost := func(id string, state HostState, version string) *Host {
		return &Host{
			ID:                  id,
			ControlPlaneVersion: version,
			Status:              &HostStatus{State: state},
		}
	}

	for _, tc := range []struct {
		name     string
		hosts    []*Host
		expected error
	}{
		{
			name: "healthy and degraded hosts are ready",
			hosts: []*Host{
				newHost("host-1", HostStateHealthy, "v1.0.0"),
				newHost("host-2", HostStateDegraded, "v1.0.0"),
			},
		},
		{
			name: "unreachable host",
			hosts: []*Host{
				newHost("host-1", HostStateHealthy, "v1.0.0"),
				newHost("host-2", HostStateUnreachable, "v1.0.0"),
			},
			expected: ErrHostUnreachable,
		},
		{
			name: "host that predates version reporting",
			hosts: []*Host{
				newHost("host-1", HostStateHealthy, "v1.0.0"),
				newHost("host-2", HostStateHealthy, ""),
			},
			expected: ErrPartiallyUpgraded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRotationReady(tc.hosts)
			if tc.expected == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tc.expected)
			}
		})
	}
}

func TestControlPlaneVersionStorage(t *testing.T) {
	stored := toStorage(&Host{ID: "host-1", ControlPlaneVersion: "v1.0.0"})
	assert.Equal(t, "v1.0.0", stored.ControlPlaneVersion)

	restored, err := fromStorage(stored, &StoredHostStatus{HostID: "host-1"})
	assert.NoError(t, err)
	assert.Equal(t, "v1.0.0", restored.ControlPlaneVersion)

	// Records written before the field existed load with an empty version.
	restored, err = fromStorage(&StoredHost{ID: "host-1"}, &StoredHostStatus{HostID: "host-1"})
	assert.NoError(t, err)
	assert.Empty(t, restored.ControlPlaneVersion)
}
