package workflows

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/database"
)

func TestGetInstancesByHostIncludesServiceHosts(t *testing.T) {
	api := &database.ServiceSpec{ServiceID: "api", ServiceType: "postgrest", HostIDs: []string{"host-1", "host-3"}}
	spec := &database.Spec{
		DatabaseID:      "db",
		DatabaseName:    "db",
		PostgresVersion: "18.7",
		SpockVersion:    "5",
		Nodes: []*database.Node{
			{Name: "n1", HostIDs: []string{"host-1"}},
			{Name: "n2", HostIDs: []string{"host-2"}},
		},
		Services: []*database.ServiceSpec{api},
	}

	groups, err := (&Workflows{}).getInstancesByHost(nil, spec, nil)
	require.NoError(t, err)

	require.Len(t, groups, 3)
	assert.Len(t, groups["host-1"].Current, 1)
	assert.Equal(t, []*database.ServiceSpec{api}, groups["host-1"].Services)
	assert.Len(t, groups["host-2"].Current, 1)
	assert.Empty(t, groups["host-2"].Services)
	// host-3 only runs the service, so it has no instances to validate.
	assert.Empty(t, groups["host-3"].Current)
	assert.Equal(t, []*database.ServiceSpec{api}, groups["host-3"].Services)
}

func TestLatestServiceVersionErrors(t *testing.T) {
	services := []*database.ServiceSpec{
		{ServiceID: "api", ServiceType: "postgrest", Version: "latest"},
		{ServiceID: "pinned-api", ServiceType: "postgrest", Version: "14.5"},
		{ServiceID: "mcp-server", ServiceType: "mcp", Version: "latest"},
	}

	for _, tc := range []struct {
		name     string
		hosts    []hostServiceVersions
		expected []string
	}{
		{
			name: "hosts agree",
			hosts: []hostServiceVersions{
				{hostID: "host-1", versions: map[string]string{"api": "14.18", "mcp-server": "1.1.0"}},
				{hostID: "host-2", versions: map[string]string{"api": "14.18", "mcp-server": "1.1.0"}},
			},
		},
		{
			name: "hosts disagree on a latest service",
			hosts: []hostServiceVersions{
				{hostID: "host-1", versions: map[string]string{"api": "14.5", "mcp-server": "1.1.0"}},
				{hostID: "host-2", versions: map[string]string{"api": "14.10", "mcp-server": "1.1.0"}},
				{hostID: "host-3", versions: map[string]string{"api": "14.10"}},
			},
			expected: []string{
				`service "api": hosts have different versions of postgrest installed (host-1 has 14.5, host-2 has 14.10, host-3 has 14.10). install the same version on every host or request a specific version`,
			},
		},
		{
			name: "pinned versions are checked on each host instead",
			hosts: []hostServiceVersions{
				{hostID: "host-1", versions: map[string]string{"pinned-api": "14.5"}},
				{hostID: "host-2", versions: map[string]string{"pinned-api": "14.6"}},
			},
		},
		{
			name: "a single host",
			hosts: []hostServiceVersions{
				{hostID: "host-1", versions: map[string]string{"api": "14.5"}},
			},
		},
		{
			name: "no service versions, such as on swarm",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, latestServiceVersionErrors(services, tc.hosts))
		})
	}
}
