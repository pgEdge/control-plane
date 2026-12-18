package database

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/resource"
)

func TestPostgresDatabaseRestorePending(t *testing.T) {
	stored := func(prev *PostgresDatabaseResource, needsRecreate bool, applyErr string) *resource.Context {
		data, err := resource.ToResourceData(prev)
		require.NoError(t, err)
		data.NeedsRecreate = needsRecreate
		data.Error = applyErr
		state := resource.NewState()
		state.Add(data)
		return &resource.Context{State: state}
	}
	restored := &PostgresDatabaseResource{NodeName: "n1", DatabaseName: "app", RenameFrom: "src", HasRestoreConfig: true}
	plain := &PostgresDatabaseResource{NodeName: "n1", DatabaseName: "app"}

	for _, tc := range []struct {
		name     string
		desired  PostgresDatabaseResource
		rc       *resource.Context
		expected bool
	}{
		{"first restore", *restored, &resource.Context{State: resource.NewState()}, true},
		{"first create", *plain, &resource.Context{State: resource.NewState()}, false},
		{"restored before", *restored, stored(restored, false, ""), false},
		{"failed restore", *restored, stored(restored, true, "failed to create resource"), true},
		{"failed create", *plain, stored(plain, true, "failed to create resource"), false},
		{"missing after restore", *restored, stored(restored, true, ""), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tc.desired
			require.Equal(t, tc.expected, p.restorePending(tc.rc))
		})
	}
}
