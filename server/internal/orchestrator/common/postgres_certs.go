package common

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/samber/do"
	"github.com/spf13/afero"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/ds"
	"github.com/pgEdge/control-plane/server/internal/filesystem"
	"github.com/pgEdge/control-plane/server/internal/resource"
)

var _ resource.Resource = (*PostgresCerts)(nil)

const ResourceTypePostgresCerts resource.Type = "common.postgres_certs"

func PostgresCertsIdentifier(instanceID string) resource.Identifier {
	return resource.Identifier{
		ID:   instanceID,
		Type: ResourceTypePostgresCerts,
	}
}

type PostgresCerts struct {
	InstanceID        string   `json:"instance_id"`
	HostID            string   `json:"host_id"`
	InstanceAddresses []string `json:"instance_addresses"`
	ParentID          string   `json:"parent_id"`
	OwnerUID          int      `json:"owner_uid"`
	OwnerGID          int      `json:"owner_gid"`
	CaCert            []byte   `json:"ca_cert"`
	ServerCert        []byte   `json:"server_cert"`
	ServerKey         []byte   `json:"server_key"`
	SuperuserCert     []byte   `json:"superuser_cert"`
	SuperuserKey      []byte   `json:"superuser_key"`
	ReplicationCert   []byte   `json:"replication_cert"`
	ReplicationKey    []byte   `json:"replication_key"`
	// CertificatesOutdated is set by Refresh when the CA bundle has changed
	// or a certificate wasn't issued by the signing CA, e.g. during a CA
	// rotation. It's never set in the desired state, so setting it produces a
	// diff that causes the certificates to be rewritten.
	CertificatesOutdated bool `json:"certificates_outdated,omitempty"`
}

func (c *PostgresCerts) ResourceVersion() string {
	return "1"
}

func (c *PostgresCerts) DiffIgnore() []string {
	return []string{
		"/ca_cert",
		"/server_cert",
		"/server_key",
		"/superuser_cert",
		"/superuser_key",
		"/replication_cert",
		"/replication_key",
	}
}

func (c *PostgresCerts) Executor() resource.Executor {
	return resource.HostExecutor(c.HostID)
}

func (c *PostgresCerts) Identifier() resource.Identifier {
	return PostgresCertsIdentifier(c.InstanceID)
}

func (c *PostgresCerts) Dependencies() []resource.Identifier {
	return []resource.Identifier{
		filesystem.DirResourceIdentifier(c.ParentID),
	}
}

func (c *PostgresCerts) TypeDependencies() []resource.Type {
	return nil
}

func (c *PostgresCerts) Refresh(ctx context.Context, rc *resource.Context) error {
	fs, err := do.Invoke[afero.Fs](rc.Injector)
	if err != nil {
		return err
	}

	parentFullPath, err := filesystem.DirResourceFullPath(rc, c.ParentID)
	if err != nil {
		return fmt.Errorf("failed to get parent full path: %w", err)
	}
	certsDir := filepath.Join(parentFullPath, "postgres")

	caCert, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresCaCertName))
	if err != nil {
		return fmt.Errorf("failed to read CA cert: %w", err)
	}
	serverCert, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresServerCertName))
	if err != nil {
		return fmt.Errorf("failed to read server cert: %w", err)
	}
	serverKey, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresServerKeyName))
	if err != nil {
		return fmt.Errorf("failed to read server key: %w", err)
	}
	superuserCert, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresSuperuserCertName))
	if err != nil {
		return fmt.Errorf("failed to read superuser cert: %w", err)
	}
	superuserKey, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresSuperuserKeyName))
	if err != nil {
		return fmt.Errorf("failed to read superuser key: %w", err)
	}
	replicationCert, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresReplicatorCertName))
	if err != nil {
		return fmt.Errorf("failed to read replication cert: %w", err)
	}
	replicationKey, err := ReadResourceFile(fs, filepath.Join(certsDir, database.PostgresReplicatorKeyName))
	if err != nil {
		return fmt.Errorf("failed to read replication key: %w", err)
	}

	c.CaCert = caCert
	c.ServerCert = serverCert
	c.ServerKey = serverKey
	c.SuperuserCert = superuserCert
	c.SuperuserKey = superuserKey
	c.ReplicationCert = replicationCert
	c.ReplicationKey = replicationKey

	certService, err := do.Invoke[*certificates.Service](rc.Injector)
	if err != nil {
		return err
	}
	c.CertificatesOutdated = certService.CertificatesOutdated(caCert, serverCert, superuserCert, replicationCert)

	return nil
}

func (c *PostgresCerts) Create(ctx context.Context, rc *resource.Context) error {
	_, err := c.write(ctx, rc)
	return err
}

// write writes the certificates and reports whether any file changed.
func (c *PostgresCerts) write(ctx context.Context, rc *resource.Context) (bool, error) {
	fs, err := do.Invoke[afero.Fs](rc.Injector)
	if err != nil {
		return false, err
	}
	certService, err := do.Invoke[*certificates.Service](rc.Injector)
	if err != nil {
		return false, err
	}

	parentFullPath, err := filesystem.DirResourceFullPath(rc, c.ParentID)
	if err != nil {
		return false, fmt.Errorf("failed to get parent full path: %w", err)
	}
	certsDir := filepath.Join(parentFullPath, "postgres")

	// Ensure that localhost is included in the addresses
	combined := ds.NewSet(c.InstanceAddresses...)
	combined.Add("127.0.0.1", "localhost", "::1")

	pgServerPrincipal, err := certService.PostgresServer(ctx,
		c.InstanceID,
		combined.ToSortedSlice(strings.Compare),
	)
	if err != nil {
		return false, fmt.Errorf("failed to create postgres server principal: %w", err)
	}
	pgSuperuserPrincipal, err := certService.PostgresUser(ctx, c.InstanceID, "pgedge")
	if err != nil {
		return false, fmt.Errorf("failed to create pgedge postgres user principal: %w", err)
	}
	pgReplicatorPrincipal, err := certService.PostgresUser(ctx, c.InstanceID, "patroni_replicator")
	if err != nil {
		return false, fmt.Errorf("failed to create patroni_replicator postgres user principal: %w", err)
	}

	c.CaCert = certService.CACert()
	c.ServerCert = pgServerPrincipal.CertPEM
	c.ServerKey = pgServerPrincipal.KeyPEM
	c.SuperuserCert = pgSuperuserPrincipal.CertPEM
	c.SuperuserKey = pgSuperuserPrincipal.KeyPEM
	c.ReplicationCert = pgReplicatorPrincipal.CertPEM
	c.ReplicationKey = pgReplicatorPrincipal.KeyPEM

	if err := fs.MkdirAll(certsDir, 0o700); err != nil {
		return false, fmt.Errorf("failed to create postgres certificates directory: %w", err)
	}
	if err := fs.Chown(certsDir, c.OwnerUID, c.OwnerGID); err != nil {
		return false, fmt.Errorf("failed to change ownership for certificates directory: %w", err)
	}

	files := map[string][]byte{
		database.PostgresCaCertName:         c.CaCert,
		database.PostgresServerCertName:     c.ServerCert,
		database.PostgresServerKeyName:      c.ServerKey,
		database.PostgresSuperuserCertName:  c.SuperuserCert,
		database.PostgresSuperuserKeyName:   c.SuperuserKey,
		database.PostgresReplicatorCertName: c.ReplicationCert,
		database.PostgresReplicatorKeyName:  c.ReplicationKey,
	}

	changed := false
	for name, content := range files {
		path := filepath.Join(certsDir, name)

		existing, err := ReadResourceFile(fs, path)
		if err != nil && !errors.Is(err, resource.ErrNotFound) {
			return false, fmt.Errorf("failed to read %s: %w", path, err)
		}
		if !bytes.Equal(existing, content) {
			changed = true
		}

		if err := afero.WriteFile(fs, path, content, 0o600); err != nil {
			return false, fmt.Errorf("failed to write %s: %w", path, err)
		}
		if err := fs.Chown(path, c.OwnerUID, c.OwnerGID); err != nil {
			return false, fmt.Errorf("failed to change ownership for %s: %w", path, err)
		}
	}

	c.CertificatesOutdated = false

	return changed, nil
}

// Update always reloads Postgres, even when the files are unchanged, because an
// earlier Update may have written the files and then failed to reload.
func (c *PostgresCerts) Update(ctx context.Context, rc *resource.Context) error {
	if _, err := c.write(ctx, rc); err != nil {
		return err
	}
	return c.reloadPostgres(ctx, rc)
}

// reloadPostgres makes a running Postgres load the new certificates. Patroni
// only reloads Postgres when its own config changes, so it isn't enough to
// signal Patroni.
func (c *PostgresCerts) reloadPostgres(ctx context.Context, rc *resource.Context) error {
	instance, err := resource.FromContext[*database.InstanceResource](rc, database.InstanceResourceIdentifier(c.InstanceID))
	if errors.Is(err, resource.ErrNotFound) {
		// The instance hasn't been created yet, so Postgres isn't running.
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to get instance from state: %w", err)
	}
	if instance.ConnectionInfo == nil {
		return nil
	}

	dbSvc, err := do.Invoke[*database.Service](rc.Injector)
	if err != nil {
		return err
	}
	state, err := dbSvc.GetStoredInstanceState(ctx, instance.Spec.DatabaseID, c.InstanceID)
	if err != nil && !errors.Is(err, database.ErrInstanceNotFound) {
		return fmt.Errorf("failed to get instance state: %w", err)
	}
	if state == database.InstanceStateStopped {
		// Postgres loads the new certificates when it starts.
		return nil
	}

	conn, err := instance.Connection(ctx, rc, "postgres")
	if err != nil {
		return fmt.Errorf("failed to connect to reload certificates: %w", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, "SELECT pg_reload_conf()"); err != nil {
		return fmt.Errorf("failed to reload postgres configuration: %w", err)
	}
	return nil
}

func (c *PostgresCerts) Delete(ctx context.Context, rc *resource.Context) error {
	fs, err := do.Invoke[afero.Fs](rc.Injector)
	if err != nil {
		return err
	}
	certService, err := do.Invoke[*certificates.Service](rc.Injector)
	if err != nil {
		return err
	}

	parentFullPath, err := filesystem.DirResourceFullPath(rc, c.ParentID)
	if err != nil {
		return fmt.Errorf("failed to get parent full path: %w", err)
	}
	postgresDir := filepath.Join(parentFullPath, "postgres")

	if err := fs.RemoveAll(postgresDir); err != nil {
		return fmt.Errorf("failed to remove certificates directory: %w", err)
	}

	if err := certService.RemovePostgresUser(ctx, c.InstanceID, "pgedge"); err != nil {
		return fmt.Errorf("failed to remove pgedge postgres user principal: %w", err)
	}
	if err := certService.RemovePostgresUser(ctx, c.InstanceID, "patroni_replicator"); err != nil {
		return fmt.Errorf("failed to remove patroni_replicator postgres user principal: %w", err)
	}
	if err := certService.RemovePostgresServer(ctx, c.InstanceID); err != nil {
		return fmt.Errorf("failed to remove postgres server principal: %w", err)
	}

	return nil
}
