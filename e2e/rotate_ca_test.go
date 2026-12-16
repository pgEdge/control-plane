//go:build e2e_test

package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	controlplane "github.com/pgEdge/control-plane/api/apiv1/gen/control_plane"
	"github.com/pgEdge/control-plane/client"
)

// TestRotateCA isn't parallel because every Control Plane server restarts
// during the rotation.
func TestRotateCA(t *testing.T) {
	hostIDs := fixture.HostIDs()
	require.GreaterOrEqual(t, len(hostIDs), 2, "fixture must provide at least 2 hosts")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	username, password := "admin", "password"
	db := fixture.NewDatabaseFixture(ctx, t, &controlplane.CreateDatabaseRequest{
		Spec: &controlplane.DatabaseSpec{
			DatabaseName: "test_rotate_ca",
			DatabaseUsers: []*controlplane.DatabaseUserSpec{
				{
					Username:   username,
					Password:   pointerTo(password),
					DbOwner:    pointerTo(true),
					Attributes: []string{"LOGIN", "SUPERUSER"},
				},
			},
			Port:        pointerTo(0),
			PatroniPort: pointerTo(0),
			Nodes: []*controlplane.DatabaseNodeSpec{
				{
					Name: "n1",
					HostIds: []controlplane.Identifier{
						controlplane.Identifier(hostIDs[0]),
						controlplane.Identifier(hostIDs[1]),
					},
				},
			},
		},
	})

	oldCAs := map[string]*x509.Certificate{}
	for _, hostID := range hostIDs {
		bundle := readHostCerts(t, hostID, "ca.crt")
		require.Len(t, bundle, 1)
		oldCAs[hostID] = bundle[0]
	}
	oldToken, err := fixture.Client.GetJoinToken(ctx)
	require.NoError(t, err)

	tLog(t, "rotating CA")
	rotateResp, err := fixture.Client.RotateCA(ctx)
	require.NoError(t, err)
	// WaitForClusterTask moves to another server as each one restarts during
	// the rotation.
	rotateTask, err := fixture.Client.WaitForClusterTask(ctx, &controlplane.GetClusterTaskPayload{
		TaskID: rotateResp.Task.TaskID,
	})
	require.NoError(t, err)
	require.Equal(t, client.TaskStatusCompleted, rotateTask.Status, "rotation failed: %s", pointerValue(rotateTask.Error))

	var newCA *x509.Certificate
	for _, hostID := range hostIDs {
		bundle := readHostCerts(t, hostID, "ca.crt")
		require.Len(t, bundle, 1, "host %s should only trust the new CA", hostID)
		ca := bundle[0]
		assert.False(t, ca.Equal(oldCAs[hostID]), "host %s still trusts the old CA", hostID)
		pub, ok := ca.PublicKey.(*ecdsa.PublicKey)
		require.True(t, ok)
		assert.Equal(t, elliptic.P384(), pub.Curve)
		if newCA == nil {
			newCA = ca
		}
		assert.True(t, ca.Equal(newCA), "hosts trust different CAs")

		clientCerts := readHostCerts(t, hostID, "etcd-user.crt")
		require.NotEmpty(t, clientCerts)
		assert.NoError(t, clientCerts[0].CheckSignatureFrom(newCA), "the etcd client cert on host %s wasn't issued by the new CA", hostID)
	}

	newToken, err := fixture.Client.GetJoinToken(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, oldToken.Token, newToken.Token)

	// The Control Plane connects to each instance with the new certificates,
	// so instances only report as available if Postgres loaded them.
	require.True(t, waitFor(func() bool {
		if err := db.Refresh(ctx); err != nil {
			return false
		}
		for _, inst := range db.Instances {
			if inst.State != "available" {
				return false
			}
		}
		return true
	}, 2*time.Minute), "instances should be available after the rotation")

	// Restarting the replica makes it reconnect to the primary, so replication
	// must work with the new certificates.
	replica := db.GetInstance(And(WithNode("n1"), WithRole("replica")))
	require.NotNil(t, replica)
	require.NoError(t, db.RestartInstance(ctx, RestartInstanceOptions{InstanceID: replica.ID}))

	db.WithConnection(ctx, ConnectionOptions{
		Matcher:  And(WithNode("n1"), WithRole("primary")),
		Username: username,
		Password: password,
	}, t, func(conn *pgx.Conn) {
		_, err := conn.Exec(ctx, "CREATE TABLE rotated (id int); INSERT INTO rotated VALUES (1);")
		require.NoError(t, err)
	})
	require.True(t, waitFor(func() bool {
		var count int
		db.WithConnection(ctx, ConnectionOptions{
			InstanceID: replica.ID,
			Username:   username,
			Password:   password,
		}, t, func(conn *pgx.Conn) {
			_ = conn.QueryRow(ctx, "SELECT count(*) FROM rotated").Scan(&count)
		})
		return count == 1
	}, time.Minute), "the replica should replicate after the rotation")
}

func readHostCerts(t testing.TB, hostID, name string) []*x509.Certificate {
	t.Helper()

	host, err := fixture.Client.GetHost(context.Background(), &controlplane.GetHostPayload{
		HostID: controlplane.Identifier(hostID),
	})
	require.NoError(t, err)

	out, err := fixture.RunCmdOnHost(hostID, fmt.Sprintf("cat %s", filepath.Join(host.DataDir, "certificates", name)))
	require.NoError(t, err)

	var certs []*x509.Certificate
	data := []byte(out)
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return certs
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		require.NoError(t, err)
		certs = append(certs, cert)
	}
}

func pointerValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
