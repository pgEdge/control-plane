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
