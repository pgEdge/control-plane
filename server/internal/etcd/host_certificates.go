package etcd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/restart"
)

// writeHostCertificates rewrites this host's etcd certificates from the
// certificate service. It reports whether the server must restart to load the
// CA bundle, because the bundle changed after the server started.
func writeHostCertificates(
	ctx context.Context,
	certSvc *certificates.Service,
	cfg config.Config,
	embedded bool,
) (bool, error) {
	if certSvc == nil {
		return false, errors.New("etcd not initialized")
	}
	if err := certSvc.Reload(ctx); err != nil {
		return false, err
	}

	clientPrincipal, err := certSvc.HostEtcdUser(ctx, cfg.HostID)
	if err != nil {
		return false, fmt.Errorf("failed to get client principal: %w", err)
	}
	creds := &HostCredentials{
		CaCert:     certSvc.CACert(),
		ClientCert: clientPrincipal.CertPEM,
		ClientKey:  clientPrincipal.KeyPEM,
	}
	if embedded {
		if err := addEtcdServerCredentials(ctx, cfg.HostID, cfg.PeerAddresses, certSvc, creds); err != nil {
			return false, err
		}
	}

	dir := filepath.Join(cfg.DataDir, "certificates")
	files := []struct {
		name     string
		mode     fs.FileMode
		contents []byte
	}{
		// etcd reads each key pair on every handshake, so a handshake between
		// writing a key and its cert fails and is retried.
		{"etcd-user.key", 0o600, creds.ClientKey},
		{"etcd-user.crt", 0o644, creds.ClientCert},
		{"etcd-server.key", 0o600, creds.ServerKey},
		{"etcd-server.crt", 0o644, creds.ServerCert},
		{"ca.crt", 0o644, creds.CaCert},
	}
	for _, f := range files {
		if len(f.contents) == 0 {
			continue
		}
		if err := writeFileIfChanged(filepath.Join(dir, f.name), f.contents, f.mode); err != nil {
			return false, err
		}
	}

	info, err := os.Stat(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return false, fmt.Errorf("failed to stat CA cert: %w", err)
	}
	return info.ModTime().After(restart.StartedAt()), nil
}

// writeFileIfChanged replaces the file atomically, so that readers never see a
// partial write, and leaves it alone if its contents are unchanged.
func writeFileIfChanged(path string, contents []byte, mode fs.FileMode) error {
	existing, err := os.ReadFile(path)
	if err == nil && bytes.Equal(existing, contents) {
		return nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("failed to read %s: %w", path, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to create temporary file for %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())

	if _, err := tmp.Write(contents); err != nil {
		tmp.Close()
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return fmt.Errorf("failed to set mode on %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("failed to replace %s: %w", path, err)
	}
	return nil
}
