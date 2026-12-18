package operations_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/database/operations"
	"github.com/pgEdge/control-plane/server/internal/resource"
)

// A node with a pending restore marker must finish the restore rather than be
// synced from another node, whether or not the node is in the state.
func TestUpdateDatabaseFinishesPendingRestore(t *testing.T) {
	n1 := makeInstance(t, "n1", 1)
	n2 := makeInstance(t, "n2", 1)
	n3 := makeInstance(t, "n3", 1)

	start := makeState(t,
		[]resource.Resource{
			n1.Instance,
			&database.NodeResource{Name: "n1", PrimaryInstanceID: n1.InstanceID(), InstanceIDs: []string{n1.InstanceID()}},
			&database.PostgresDatabaseResource{NodeName: "n1", DatabaseName: "test"},
			// n2 stopped before its node was added back.
			n2.Instance,
			&database.PendingRestoreResource{NodeName: "n2", SourceDatabaseName: "src"},
			// n3 stopped after its node was added back.
			n3.Instance,
			&database.NodeResource{Name: "n3", PrimaryInstanceID: n3.InstanceID(), InstanceIDs: []string{n3.InstanceID()}},
			&database.PendingRestoreResource{NodeName: "n3", SourceDatabaseName: "src"},
		},
		append(append(n1.InstanceDependencies, n2.InstanceDependencies...), n3.InstanceDependencies...),
	)
	nodes := []*operations.NodeResources{
		{NodeName: "n1", InstanceResources: []*database.InstanceResources{n1}, DatabaseName: "test"},
		{NodeName: "n2", InstanceResources: []*database.InstanceResources{n2}, DatabaseName: "test", SourceNode: "n1"},
		{NodeName: "n3", InstanceResources: []*database.InstanceResources{n3}, DatabaseName: "test"},
	}

	plans, err := operations.UpdateDatabase(operations.UpdateDatabaseOptions{}, start, nodes, nil)
	require.NoError(t, err)

	var deleted []string
	restoring := map[string]bool{}
	for _, plan := range plans {
		for _, phase := range plan {
			for _, event := range phase {
				switch event.Resource.Identifier.Type {
				case database.ResourceTypeWaitForSyncEvent:
					t.Fatalf("restored node must not be synced from another node: %s", event.Resource.Identifier)
				case database.ResourceTypePostgresDatabase:
					db, err := resource.ToResource[*database.PostgresDatabaseResource](event.Resource)
					require.NoError(t, err)
					restoring[db.NodeName] = db.HasRestoreConfig && db.RenameFrom == "src"
				case database.ResourceTypePendingRestore:
					require.Equal(t, resource.EventTypeDelete, event.Type)
					deleted = append(deleted, event.Resource.Identifier.ID)
				}
			}
		}
	}
	require.Equal(t, map[string]bool{"n2": true, "n3": true}, restoring)
	require.ElementsMatch(t, []string{"n2", "n3"}, deleted)
}
