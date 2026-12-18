package database

import (
	"testing"

	"github.com/samber/do"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/postgres"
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

func TestPostgresDatabaseSavedRestoreSnapshot(t *testing.T) {
	desired := &PostgresDatabaseResource{NodeName: "n1", DatabaseName: "app", HasRestoreConfig: true}
	snapshot := &RestoreSnapshot{
		Sets:   []postgres.ReplicationSet{{SetID: 1, SetName: "default", RepInsert: true}},
		Tables: []postgres.ReplicationSetTable{{SetID: 1, SetRelOID: 16384, SetAttList: []string{"id"}}},
	}

	// The first attempt has nothing saved.
	rc := &resource.Context{State: resource.NewState()}
	saved, err := desired.savedRestoreSnapshot(rc)
	require.NoError(t, err)
	require.Nil(t, saved)

	// A failed attempt is stored with its snapshot, and the retry gets it back.
	failed := *desired
	failed.RestoreSnapshot = snapshot
	data, err := resource.ToResourceData(&failed)
	require.NoError(t, err)
	data.NeedsRecreate = true
	data.Error = "failed to create resource"
	rc.State.Add(data)
	saved, err = desired.savedRestoreSnapshot(rc)
	require.NoError(t, err)
	require.Equal(t, snapshot, saved)

	// Without a snapshot, the attributes are unchanged, so existing resources
	// don't get a diff.
	data, err = resource.ToResourceData(desired)
	require.NoError(t, err)
	require.NotContains(t, string(data.Attributes), "restore_snapshot")
}

func TestPostgresDatabaseFailedRetryKeepsRestoreSnapshot(t *testing.T) {
	desired := &PostgresDatabaseResource{NodeName: "n1", DatabaseName: "app", HasRestoreConfig: true}
	snapshot := &RestoreSnapshot{
		Sets: []postgres.ReplicationSet{{SetID: 1, SetName: "default", RepInsert: true}},
	}

	failed := *desired
	failed.RestoreSnapshot = snapshot
	stored, err := resource.ToResourceData(&failed)
	require.NoError(t, err)
	stored.NeedsRecreate = true
	stored.Error = "failed to create resource"
	state := resource.NewState()
	state.Add(stored)
	registry := resource.NewRegistry()
	RegisterResourceTypes(registry)

	// The retry fails on its first step, because the injector is empty.
	data, err := resource.ToResourceData(desired)
	require.NoError(t, err)
	event := &resource.Event{Type: resource.EventTypeCreate, Resource: data}
	rc := &resource.Context{State: state, Registry: registry, Injector: do.New()}
	require.NoError(t, event.Apply(t.Context(), rc))
	require.NotEmpty(t, event.Resource.Error)

	retried, err := resource.ToResource[*PostgresDatabaseResource](event.Resource)
	require.NoError(t, err)
	require.Equal(t, snapshot, retried.RestoreSnapshot)
}
