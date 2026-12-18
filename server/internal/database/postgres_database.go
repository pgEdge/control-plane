package database

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"
	"github.com/samber/do"

	"github.com/pgEdge/control-plane/server/internal/postgres"
	"github.com/pgEdge/control-plane/server/internal/resource"
	"github.com/pgEdge/control-plane/server/internal/utils"
)

var _ resource.Resource = (*PostgresDatabaseResource)(nil)

const ResourceTypePostgresDatabase resource.Type = "database.postgres_database"

func PostgresDatabaseResourceIdentifier(nodeName, dbName string) resource.Identifier {
	return resource.Identifier{
		Type: ResourceTypePostgresDatabase,
		ID:   fmt.Sprintf("%s:%s", nodeName, dbName),
	}
}

type PostgresDatabaseResource struct {
	DatabaseID         string                `json:"database_id"`
	NodeName           string                `json:"node_name"`
	DatabaseName       string                `json:"database_name"`
	Owner              string                `json:"owner"`
	RenameFrom         string                `json:"rename_from"`
	HasRestoreConfig   bool                  `json:"has_restore_config"`
	ExtraDependencies  []resource.Identifier `json:"extra_dependencies"`
	PostDatabaseCreate *Script               `json:"post_database_create,omitempty"`
	// RestoreSnapshot is only set while a failed restore is waiting to be
	// retried.
	RestoreSnapshot *RestoreSnapshot `json:"restore_snapshot,omitempty"`
}

// RestoreSnapshot is the replication set membership from a restored catalog.
// A failed postRestore attempt saves it with the resource, so the retry
// restores it rather than reading a catalog that the attempt changed.
type RestoreSnapshot struct {
	Sets   []postgres.ReplicationSet      `json:"sets"`
	Tables []postgres.ReplicationSetTable `json:"tables"`
}

func (p *PostgresDatabaseResource) ResourceVersion() string {
	return "1"
}

func (p *PostgresDatabaseResource) DiffIgnore() []string {
	return nil
}

func (p *PostgresDatabaseResource) Executor() resource.Executor {
	return resource.PrimaryExecutor(p.NodeName)
}

func (p *PostgresDatabaseResource) Identifier() resource.Identifier {
	return PostgresDatabaseResourceIdentifier(p.NodeName, p.DatabaseName)
}

func (p *PostgresDatabaseResource) Dependencies() []resource.Identifier {
	return slices.Concat(
		[]resource.Identifier{NodeResourceIdentifier(p.NodeName)},
		p.ExtraDependencies,
	)
}

func (p *PostgresDatabaseResource) TypeDependencies() []resource.Type {
	return nil
}

func (p *PostgresDatabaseResource) Refresh(ctx context.Context, rc *resource.Context) error {
	node, err := resource.FromContext[*NodeResource](rc, NodeResourceIdentifier(p.NodeName))
	if err != nil {
		return fmt.Errorf("failed to get node resource: %w", err)
	}
	primary, err := node.PrimaryInstance(ctx, rc)
	if err != nil {
		return fmt.Errorf("failed to get primary instance: %w", err)
	}

	conn, err := primary.Connection(ctx, rc, p.DatabaseName)
	if postgres.IsDatabaseNotExists(err) {
		return fmt.Errorf("%w: database does not exist", resource.ErrNotFound)
	} else if err != nil {
		return fmt.Errorf("failed to connect to primary instance: %w", err)
	}
	defer conn.Close(ctx)

	if primary.Spec.UsesSpock() {
		if err := p.refreshSpockNode(ctx, conn); err != nil {
			return err
		}
	}

	if err := SetScriptNeedsToRun(ctx, rc, p.PostDatabaseCreate); err != nil {
		return err
	}

	return nil
}

func (p *PostgresDatabaseResource) refreshSpockNode(ctx context.Context, conn *pgx.Conn) error {
	// Check that Spock is enabled and that the spock node exists
	enabled, err := postgres.IsSpockEnabled().Scalar(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to check if spock is enabled: %w", err)
	}
	if !enabled {
		return fmt.Errorf("%w: spock not enabled", resource.ErrNotFound)
	}

	needsCreate, err := postgres.NodeNeedsCreate(p.NodeName).Scalar(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to check if node needs to be created: %w", err)
	}
	if needsCreate {
		return resource.ErrNotFound
	}

	return nil
}

func (p *PostgresDatabaseResource) Create(ctx context.Context, rc *resource.Context) error {
	restorePending := p.restorePending(rc)
	if restorePending {
		// Loaded before anything below can fail, so that a failed attempt
		// keeps the snapshot that an earlier attempt saved.
		snapshot, err := p.savedRestoreSnapshot(rc)
		if err != nil {
			return err
		}
		p.RestoreSnapshot = snapshot
	}

	orch, err := do.Invoke[Orchestrator](rc.Injector)
	if err != nil {
		return err
	}

	node, err := resource.FromContext[*NodeResource](rc, NodeResourceIdentifier(p.NodeName))
	if err != nil {
		return fmt.Errorf("failed to get node resource: %w", err)
	}
	primary, err := node.PrimaryInstance(ctx, rc)
	if err != nil {
		return fmt.Errorf("failed to get primary instance: %w", err)
	}
	dsn, err := orch.NodeDSN(ctx, rc, p.NodeName, node.PrimaryInstanceID, p.DatabaseName)
	if err != nil {
		return fmt.Errorf("failed to get node dsn: %w", err)
	}

	if restorePending {
		if err := p.postRestore(ctx, rc, primary, dsn); err != nil {
			return err
		}
	} else {
		if err := p.create(ctx, rc, primary, dsn); err != nil {
			return err
		}
	}

	if err := p.updateOwner(ctx, rc, primary); err != nil {
		return err
	}

	return nil
}

func (p *PostgresDatabaseResource) Update(ctx context.Context, rc *resource.Context) error {
	return p.Create(ctx, rc)
}

func (p *PostgresDatabaseResource) Delete(ctx context.Context, rc *resource.Context) error {
	// This is intentional. We don't want to delete any data or disrupt spock
	// operations outside of specific operations.
	return nil
}

func (p *PostgresDatabaseResource) postRestore(ctx context.Context, rc *resource.Context, primary *InstanceResource, dsn *postgres.DSN) error {
	if err := p.renameDB(ctx, rc, primary); err != nil {
		return err
	}

	conn, err := primary.Connection(ctx, rc, p.DatabaseName)
	if err != nil {
		return fmt.Errorf("failed to connect to instance: %w", err)
	}
	defer conn.Close(ctx)

	if err := p.validateIsPrimary(ctx, primary, conn); err != nil {
		return err
	}

	if !primary.Spec.UsesSpock() {
		return nil
	}

	snapshot := p.RestoreSnapshot
	if snapshot == nil {
		snapshot, err = readRestoreSnapshot(ctx, conn)
		if err != nil {
			return err
		}
	}
	// Saved with the resource if this attempt fails.
	p.RestoreSnapshot = snapshot

	// This also runs when Spock isn't enabled, because an earlier attempt can
	// fail after dropping Spock but before dropping the slots and origins.
	err = postgres.DropSpockAndCleanupSlots(p.DatabaseName).Exec(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to drop spock: %w", err)
	}

	if snapshot != nil {
		// The tables are added to the restored replication sets below.
		err = postgres.InitializeSpockNode(p.NodeName, dsn, false).Exec(ctx, conn)
		if err != nil {
			return fmt.Errorf("failed to reinitialize spock: %w", err)
		}
		err = postgres.RestoreReplicationSets(snapshot.Sets, snapshot.Tables).Exec(ctx, conn)
		if err != nil {
			return fmt.Errorf("failed to restore spock replication sets: %w", err)
		}
	} else {
		// The restored database doesn't have Spock, so its tables are added
		// to the replication sets when the Spock node is created, like in
		// create.
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return postgres.InitializeSpockNode(p.NodeName, dsn, true).Exec(ctx, tx)
		})
		if err != nil {
			return fmt.Errorf("failed to initialize spock: %w", err)
		}
	}
	p.RestoreSnapshot = nil

	return nil
}

// readRestoreSnapshot returns nil if the restored database doesn't have Spock.
func readRestoreSnapshot(ctx context.Context, conn *pgx.Conn) (*RestoreSnapshot, error) {
	enabled, err := postgres.IsSpockEnabled().Scalar(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("failed to check if spock is enabled: %w", err)
	}
	if !enabled {
		return nil, nil
	}
	sets, err := postgres.GetReplicationSets().Structs(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("failed to query replication sets: %w", err)
	}
	tabs, err := postgres.GetReplicationSetTables().Structs(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("failed to query replication set tables: %w", err)
	}
	return &RestoreSnapshot{Sets: sets, Tables: tabs}, nil
}

// savedRestoreSnapshot returns the snapshot that a failed attempt saved, if
// any.
func (p *PostgresDatabaseResource) savedRestoreSnapshot(rc *resource.Context) (*RestoreSnapshot, error) {
	data, ok := rc.State.Get(p.Identifier())
	if !ok {
		return nil, nil
	}
	saved, err := resource.ToResource[*PostgresDatabaseResource](data)
	if err != nil {
		return nil, fmt.Errorf("failed to read saved database resource: %w", err)
	}
	return saved.RestoreSnapshot, nil
}

func (p *PostgresDatabaseResource) create(ctx context.Context, rc *resource.Context, primary *InstanceResource, dsn *postgres.DSN) error {
	if err := p.createDB(ctx, rc, primary); err != nil {
		return err
	}

	conn, err := primary.Connection(ctx, rc, p.DatabaseName)
	if err != nil {
		return fmt.Errorf("failed to connect to instance: %w", err)
	}
	defer conn.Close(ctx)

	if err := p.validateIsPrimary(ctx, primary, conn); err != nil {
		return err
	}

	if primary.Spec.UsesSpock() {
		fixed, err := fixSpockBeta1Catalog(ctx, conn)
		if err != nil {
			return err
		}
		if fixed {
			if logger, err := do.Invoke[zerolog.Logger](rc.Injector); err == nil {
				logger.Info().
					Str("node_name", p.NodeName).
					Str("instance_id", primary.Spec.InstanceID).
					Msg("updated the spock 6.0.0-beta1 catalog to beta2")
			}
		}
		// Spock can be added to an existing database, so we add its existing
		// tables to the replication sets when the Spock node is created. This
		// happens in a transaction so that a failure to add them can't leave
		// a node that would skip them on the next attempt.
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return postgres.InitializeSpockNode(p.NodeName, dsn, true).Exec(ctx, tx)
		})
		if err != nil {
			return fmt.Errorf("failed to initialize spock: %w", err)
		}
	}
	if err := ExecuteScript(ctx, rc, conn, p.PostDatabaseCreate); err != nil {
		return fmt.Errorf("failed to execute post-database-create script: %w", err)
	}

	return nil
}

func (p *PostgresDatabaseResource) createDB(ctx context.Context, rc *resource.Context, primary *InstanceResource) error {
	conn, err := primary.Connection(ctx, rc, "postgres")
	if err != nil {
		return fmt.Errorf("failed to connect to 'postgres' database on primary instance: %w", err)
	}
	defer conn.Close(ctx)

	err = postgres.CreateDatabase(p.DatabaseName).Exec(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to create database '%s': %w", p.DatabaseName, err)
	}

	return nil
}

func (p *PostgresDatabaseResource) renameDB(ctx context.Context, rc *resource.Context, primary *InstanceResource) error {
	// Short circuit if we don't have a previous name or if the database name is
	// the same.
	if p.RenameFrom == "" || p.RenameFrom == p.DatabaseName {
		return nil
	}

	// This operation can be flaky because of other processes connected to the
	// database. We retry it a few times to avoid failing the entire create
	// operation.
	err := utils.Retry(3, 500*time.Millisecond, func() error {
		conn, err := primary.Connection(ctx, rc, "postgres")
		if err != nil {
			return fmt.Errorf("failed to connect to 'postgres' database on instance: %w", err)
		}
		defer conn.Close(ctx)

		return postgres.
			RenameDB(p.RenameFrom, p.DatabaseName).
			Exec(ctx, conn)
	})
	if err != nil {
		return fmt.Errorf("failed to rename database '%s' to '%s': %w", p.RenameFrom, p.DatabaseName, err)
	}

	return nil
}

func (p *PostgresDatabaseResource) updateOwner(ctx context.Context, rc *resource.Context, primary *InstanceResource) error {
	if p.Owner == "" {
		return nil
	}

	conn, err := primary.Connection(ctx, rc, p.DatabaseName)
	if err != nil {
		return fmt.Errorf("failed to connect to instance: %w", err)
	}
	defer conn.Close(ctx)

	tx, err := postgres.StartRepairModeTxn(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to start repair mode transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	err = postgres.AlterOwner(p.DatabaseName, p.Owner).Exec(ctx, tx)
	if err != nil {
		return fmt.Errorf("failed to set database owner to '%s': %w", p.Owner, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// restorePending reports whether postRestore needs to run. It runs when the
// database is first created from a restore, and again if that failed, since a
// failed attempt can leave the Spock catalog that was copied with the data.
func (p *PostgresDatabaseResource) restorePending(rc *resource.Context) bool {
	if !p.HasRestoreConfig {
		return false
	}
	// State.Get rather than FromContext, because a failed attempt is in the
	// state with NeedsRecreate set.
	data, ok := rc.State.Get(p.Identifier())
	return !ok || (data.NeedsRecreate && data.Error != "")
}

func (p *PostgresDatabaseResource) validateIsPrimary(ctx context.Context, primary *InstanceResource, conn *pgx.Conn) error {
	isReplica, err := postgres.IsInRecovery().Scalar(ctx, conn)
	if err != nil {
		return fmt.Errorf("failed to check if instance is in recovery: %w", err)
	}
	if isReplica {
		return fmt.Errorf("unable to reconcile database: instance '%s' is replica", primary.Spec.InstanceID)
	}

	return nil
}
