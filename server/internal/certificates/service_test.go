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
