package certificates_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/storage"
	"github.com/pgEdge/control-plane/server/internal/storage/storagetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestService(t *testing.T) {
	t.Run("basic usage", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())
		service := certificates.NewService(store)

		ctx := context.Background()
		assert.NoError(t, service.Start(ctx))

		// Create a postgres user principal
		instanceID := uuid.NewString()
		principal, err := service.PostgresUser(ctx, instanceID, "postgres")
		assert.NoError(t, err)
		assert.NotNil(t, principal)

		// Verify the principal's certificate
		assert.NoError(t, service.Verify(principal.CertPEM))

		// Simulate restoring the service from the stored CA on the next startup
		restored := certificates.NewService(store)
		assert.NoError(t, restored.Start(ctx))

		// Verify that the restored service has the same CA
		assert.NoError(t, restored.Verify(principal.CertPEM))

		// Re-run the get principal operation to ensure the principal was stored
		restoredPrincipal, err := service.PostgresUser(ctx, instanceID, "postgres")
		assert.NoError(t, err)
		assert.NotNil(t, restoredPrincipal)

		assert.Equal(t, principal.ID, restoredPrincipal.ID)
		assert.Equal(t, principal.CertPEM, restoredPrincipal.CertPEM)
		assert.Equal(t, principal.KeyPEM, restoredPrincipal.KeyPEM)
	})

	t.Run("postgres user TLS requires TLS 1.3", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())
		service := certificates.NewService(store)

		ctx := context.Background()
		assert.NoError(t, service.Start(ctx))

		cfg, err := service.PostgresUserTLS(ctx, uuid.NewString(), "host-1", "pgedge")
		require.NoError(t, err)
		assert.Equal(t, uint16(tls.VersionTLS13), cfg.MinVersion)
	})

	t.Run("root CA is P-384 with SHA-384 and a 3-year lifetime", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())
		service := certificates.NewService(store)

		ctx := context.Background()
		require.NoError(t, service.Start(ctx))

		ca := storedRootCA(t, store)

		assertP384(t, ca.Cert.PublicKey)
		assert.Equal(t, x509.ECDSAWithSHA384, ca.Cert.SignatureAlgorithm)
		assert.WithinDuration(t,
			ca.Cert.NotBefore.Add(certificates.CAValidity),
			ca.Cert.NotAfter,
			time.Minute,
		)
	})

	t.Run("principals are P-384, signed with SHA-384, and within the CA lifetime", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())
		service := certificates.NewService(store)

		ctx := context.Background()
		require.NoError(t, service.Start(ctx))

		ca := storedRootCA(t, store)
		instanceID := uuid.NewString()
		hostID := uuid.NewString()
		addresses := []string{"127.0.0.1", "localhost"}

		for name, get := range map[string]func() (*certificates.Principal, error){
			"postgres user": func() (*certificates.Principal, error) {
				return service.PostgresUser(ctx, instanceID, "pgedge")
			},
			"postgres server": func() (*certificates.Principal, error) {
				return service.PostgresServer(ctx, instanceID, addresses)
			},
			"instance etcd user": func() (*certificates.Principal, error) {
				return service.InstanceEtcdUser(ctx, instanceID)
			},
			"host etcd user": func() (*certificates.Principal, error) {
				return service.HostEtcdUser(ctx, hostID)
			},
			"etcd server": func() (*certificates.Principal, error) {
				return service.EtcdServer(ctx, hostID, addresses)
			},
		} {
			t.Run(name, func(t *testing.T) {
				principal, err := get()
				require.NoError(t, err)

				cert := parseCertPEM(t, principal.CertPEM)
				assertP384(t, cert.PublicKey)
				assert.Equal(t, x509.ECDSAWithSHA384, cert.SignatureAlgorithm)
				assert.False(t, cert.NotAfter.After(ca.Cert.NotAfter),
					"leaf expires at %s, after the CA at %s", cert.NotAfter, ca.Cert.NotAfter)

				keyBlock, _ := pem.Decode(principal.KeyPEM)
				require.NotNil(t, keyBlock)
				key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
				require.NoError(t, err)
				ecKey, ok := key.(*ecdsa.PrivateKey)
				require.True(t, ok, "expected an ECDSA key, got %T", key)
				assert.Equal(t, elliptic.P384(), ecKey.Curve)
			})
		}
	})

	t.Run("existing P-256 CA still loads and signs", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())

		ctx := context.Background()
		stored, err := certificates.RootCAToStored(newP256RootCA(t))
		require.NoError(t, err)
		require.NoError(t, store.CA.Create(stored).Exec(ctx))

		service := certificates.NewService(store)
		require.NoError(t, service.Start(ctx))

		principal, err := service.PostgresUser(ctx, uuid.NewString(), "pgedge")
		require.NoError(t, err)
		assert.NoError(t, service.Verify(principal.CertPEM))

		// Existing CAs aren't upgraded, so they still sign with SHA-256.
		cert := parseCertPEM(t, principal.CertPEM)
		assert.Equal(t, x509.ECDSAWithSHA256, cert.SignatureAlgorithm)
	})
}

func storedRootCA(t *testing.T, store *certificates.Store) *certificates.RootCA {
	t.Helper()

	stored, err := store.CA.Get().Exec(context.Background())
	require.NoError(t, err)
	ca, err := certificates.StoredToRootCA(stored)
	require.NoError(t, err)

	return ca
}

func parseCertPEM(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()

	block, _ := pem.Decode(certPEM)
	require.NotNil(t, block)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)

	return cert
}

func assertP384(t *testing.T, pub any) {
	t.Helper()

	ecPub, ok := pub.(*ecdsa.PublicKey)
	require.True(t, ok, "expected an ECDSA public key, got %T", pub)
	assert.Equal(t, elliptic.P384(), ecPub.Curve)
}

// newP256RootCA builds a CA like those created before the move to P-384.
func newP256RootCA(t *testing.T) *certificates.RootCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: uuid.NewString()},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(20, 0, 0),
		IsCA:                  true,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(certDER)
	require.NoError(t, err)

	return &certificates.RootCA{Cert: cert, Key: key, JoinToken: "PGEDGE-test"}
}

func TestServiceRotation(t *testing.T) {
	newService := func(t *testing.T) (*certificates.Service, *certificates.Store) {
		etcd := storagetest.NewEtcdTestServer(t)
		client := etcd.Client(t)
		store := certificates.NewStore(client, uuid.NewString())
		service := certificates.NewService(store)
		require.NoError(t, service.Start(context.Background()))
		return service, store
	}

	t.Run("full rotation", func(t *testing.T) {
		ctx := context.Background()
		service, store := newService(t)

		instanceID := uuid.NewString()
		oldBundle := service.CACert()
		oldToken := service.JoinToken()
		oldPrincipal, err := service.PostgresUser(ctx, instanceID, "pgedge")
		require.NoError(t, err)
		assert.False(t, service.CertificatesOutdated(oldBundle, oldPrincipal.CertPEM))

		// Trust: both CAs are trusted, and the current CA still signs.
		require.NoError(t, service.BeginRotation(ctx))
		require.NoError(t, service.Reload(ctx))

		trustBundle := service.CACert()
		assert.Len(t, pemBlocks(t, trustBundle), 2)
		assert.Equal(t, oldToken, service.JoinToken())
		assert.True(t, service.CertificatesOutdated(oldBundle, oldPrincipal.CertPEM))
		assert.False(t, service.CertificatesOutdated(trustBundle, oldPrincipal.CertPEM))

		principal, err := service.PostgresUser(ctx, instanceID, "pgedge")
		require.NoError(t, err)
		assert.Equal(t, oldPrincipal.CertPEM, principal.CertPEM)

		// Beginning again keeps the existing next CA.
		require.NoError(t, service.BeginRotation(ctx))
		require.NoError(t, service.Reload(ctx))
		assert.Equal(t, trustBundle, service.CACert())

		// Reissue: the next CA signs, and both CAs are still trusted.
		require.NoError(t, service.BeginReissue(ctx))
		require.NoError(t, service.Reload(ctx))

		assert.Equal(t, trustBundle, service.CACert())
		assert.True(t, service.CertificatesOutdated(trustBundle, oldPrincipal.CertPEM))

		newPrincipal, err := service.PostgresUser(ctx, instanceID, "pgedge")
		require.NoError(t, err)
		assert.NotEqual(t, oldPrincipal.CertPEM, newPrincipal.CertPEM)
		assert.False(t, service.CertificatesOutdated(trustBundle, newPrincipal.CertPEM))
		assert.NoError(t, service.Verify(oldPrincipal.CertPEM))
		assert.NoError(t, service.Verify(newPrincipal.CertPEM))

		// Complete: only the new CA is trusted.
		require.NoError(t, service.CompleteRotation(ctx))
		require.NoError(t, service.Reload(ctx))

		newBundle := service.CACert()
		require.Len(t, pemBlocks(t, newBundle), 1)
		assert.Equal(t, pemBlocks(t, trustBundle)[1], pemBlocks(t, newBundle)[0])
		assert.NotEqual(t, oldToken, service.JoinToken())
		assert.Error(t, service.Verify(oldPrincipal.CertPEM))
		assert.NoError(t, service.Verify(newPrincipal.CertPEM))
		assert.False(t, service.CertificatesOutdated(newBundle, newPrincipal.CertPEM))

		_, err = store.CA.GetNext().Exec(ctx)
		assert.ErrorIs(t, err, storage.ErrNotFound)

		// Completing again does nothing.
		require.NoError(t, service.CompleteRotation(ctx))

		// A server that starts after the rotation loads the new CA.
		restarted := certificates.NewService(store)
		require.NoError(t, restarted.Start(ctx))
		assert.Equal(t, newBundle, restarted.CACert())
		assert.Equal(t, service.JoinToken(), restarted.JoinToken())
	})

	t.Run("rotation in progress", func(t *testing.T) {
		ctx := context.Background()
		service, _ := newService(t)

		inProgress, err := service.RotationInProgress(ctx)
		require.NoError(t, err)
		assert.False(t, inProgress)

		require.NoError(t, service.BeginRotation(ctx))
		inProgress, err = service.RotationInProgress(ctx)
		require.NoError(t, err)
		assert.True(t, inProgress)

		require.NoError(t, service.BeginReissue(ctx))
		require.NoError(t, service.CompleteRotation(ctx))
		inProgress, err = service.RotationInProgress(ctx)
		require.NoError(t, err)
		assert.False(t, inProgress)
	})

	t.Run("rotation in progress reloads a stale cache", func(t *testing.T) {
		ctx := context.Background()
		service, store := newService(t)

		// Another server that trusts both CAs and hasn't refreshed since.
		other := certificates.NewService(store)
		require.NoError(t, other.Start(ctx))
		require.NoError(t, service.BeginRotation(ctx))
		require.NoError(t, other.Reload(ctx))
		bothCAs := other.CACert()

		require.NoError(t, service.BeginReissue(ctx))
		require.NoError(t, service.CompleteRotation(ctx))
		require.NoError(t, service.Reload(ctx))
		assert.Equal(t, bothCAs, other.CACert(), "the cache should be stale before the check")

		inProgress, err := other.RotationInProgress(ctx)
		require.NoError(t, err)
		assert.False(t, inProgress)
		assert.Equal(t, service.CACert(), other.CACert())
		assert.NotEqual(t, bothCAs, other.CACert())
	})

	t.Run("reissue requires a rotation", func(t *testing.T) {
		service, _ := newService(t)

		err := service.BeginReissue(context.Background())
		assert.ErrorIs(t, err, certificates.ErrNoRotationInProgress)
	})

	t.Run("complete requires reissue", func(t *testing.T) {
		ctx := context.Background()
		service, _ := newService(t)

		require.NoError(t, service.BeginRotation(ctx))
		assert.Error(t, service.CompleteRotation(ctx))
	})

	t.Run("complete without a rotation does nothing", func(t *testing.T) {
		ctx := context.Background()
		service, _ := newService(t)
		bundle := service.CACert()

		require.NoError(t, service.CompleteRotation(ctx))
		require.NoError(t, service.Reload(ctx))
		assert.Equal(t, bundle, service.CACert())
	})
}

func pemBlocks(t *testing.T, data []byte) [][]byte {
	t.Helper()

	var blocks [][]byte
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return blocks
		}
		blocks = append(blocks, block.Bytes)
	}
}

func TestNeedsRotation(t *testing.T) {
	p384, err := certificates.CreateRootCA()
	require.NoError(t, err)
	issued := p384.Cert.NotBefore
	halfLife := p384.Cert.NotAfter.Sub(issued) / 2

	for _, tc := range []struct {
		name     string
		ca       *x509.Certificate
		now      time.Time
		expected bool
	}{
		{"P-256, freshly issued", newP256RootCA(t).Cert, time.Now(), true},
		{"P-384 when issued", p384.Cert, issued, false},
		{"P-384 just before half its lifetime", p384.Cert, issued.Add(halfLife - time.Minute), false},
		{"P-384 just after half its lifetime", p384.Cert, issued.Add(halfLife + time.Minute), true},
		{"P-384 expired", p384.Cert, p384.Cert.NotAfter.Add(time.Minute), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, certificates.NeedsRotation(tc.ca, tc.now))
		})
	}
}

func TestServiceCARotationStatus(t *testing.T) {
	ctx := context.Background()

	t.Run("new CA", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		store := certificates.NewStore(etcd.Client(t), uuid.NewString())
		service := certificates.NewService(store)
		require.NoError(t, service.Start(ctx))

		status, err := service.CARotationStatus(ctx, time.Now())
		require.NoError(t, err)
		assert.False(t, status.NeedsRotation)
		assert.WithinDuration(t, status.NotBefore.Add(certificates.CAValidity), status.NotAfter, time.Minute)
	})

	t.Run("P-256 CA until rotated", func(t *testing.T) {
		etcd := storagetest.NewEtcdTestServer(t)
		store := certificates.NewStore(etcd.Client(t), uuid.NewString())
		stored, err := certificates.RootCAToStored(newP256RootCA(t))
		require.NoError(t, err)
		require.NoError(t, store.CA.Create(stored).Exec(ctx))

		service := certificates.NewService(store)
		require.NoError(t, service.Start(ctx))

		status, err := service.CARotationStatus(ctx, time.Now())
		require.NoError(t, err)
		assert.True(t, status.NeedsRotation)

		// Rotate through a second instance so that CARotationStatus must
		// reload to notice.
		other := certificates.NewService(store)
		require.NoError(t, other.Start(ctx))
		require.NoError(t, other.BeginRotation(ctx))
		require.NoError(t, other.BeginReissue(ctx))
		require.NoError(t, other.CompleteRotation(ctx))

		status, err = service.CARotationStatus(ctx, time.Now())
		require.NoError(t, err)
		assert.False(t, status.NeedsRotation)
	})
}

func TestRotationStatusUrgent(t *testing.T) {
	issued := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	status := certificates.RotationStatus{
		NeedsRotation: true,
		NotBefore:     issued,
		NotAfter:      issued.Add(400 * 24 * time.Hour),
	}
	lastQuarter := status.NotAfter.Add(-100 * 24 * time.Hour)

	assert.False(t, status.Urgent(issued.Add(200*24*time.Hour)), "at half its lifetime")
	assert.False(t, status.Urgent(lastQuarter.Add(-time.Minute)), "just before the last quarter")
	assert.True(t, status.Urgent(lastQuarter.Add(time.Minute)), "just after the last quarter")
	assert.True(t, status.Urgent(status.NotAfter.Add(time.Minute)), "expired")
}
