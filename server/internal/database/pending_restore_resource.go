package database

import (
	"context"

	"github.com/pgEdge/control-plane/server/internal/resource"
)

var _ resource.Resource = (*PendingRestoreResource)(nil)

const ResourceTypePendingRestore resource.Type = "database.pending_restore"

func PendingRestoreResourceIdentifier(nodeName string) resource.Identifier {
	return resource.Identifier{
		Type: ResourceTypePendingRestore,
		ID:   nodeName,
	}
}

// PendingRestoreResource marks a node whose data may have been restored in
// place by a restore that hasn't finished. The restore creates it before the
// data copy and deletes it in the same plan that finishes the restore. An update that finds it finishes the restore instead
// of treating the node as a new node, which would sync it from another node
// and keep the Spock catalog that was copied with the data.
type PendingRestoreResource struct {
	NodeName           string `json:"node_name"`
	SourceDatabaseName string `json:"source_database_name"`
}

func (r *PendingRestoreResource) ResourceVersion() string {
	return "1"
}

func (r *PendingRestoreResource) DiffIgnore() []string {
	return nil
}

func (r *PendingRestoreResource) Executor() resource.Executor {
	return resource.AnyExecutor()
}

func (r *PendingRestoreResource) Identifier() resource.Identifier {
	return PendingRestoreResourceIdentifier(r.NodeName)
}

func (r *PendingRestoreResource) Dependencies() []resource.Identifier {
	return nil
}

func (r *PendingRestoreResource) TypeDependencies() []resource.Type {
	return nil
}

func (r *PendingRestoreResource) Refresh(ctx context.Context, rc *resource.Context) error {
	return nil
}

func (r *PendingRestoreResource) Create(ctx context.Context, rc *resource.Context) error {
	return nil
}

func (r *PendingRestoreResource) Update(ctx context.Context, rc *resource.Context) error {
	return nil
}

func (r *PendingRestoreResource) Delete(ctx context.Context, rc *resource.Context) error {
	return nil
}
