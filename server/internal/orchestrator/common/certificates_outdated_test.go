package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/resource"
)

func TestCertificatesOutdatedDiff(t *testing.T) {
	for name, newResource := range map[string]func(outdated bool) resource.Resource{
		"postgres certs": func(outdated bool) resource.Resource {
			return &PostgresCerts{
				InstanceID:           "database-1-n1-host-1",
				HostID:               "host-1",
				ParentID:             "database-1-n1-host-1-certificates",
				CaCert:               []byte("ca"),
				CertificatesOutdated: outdated,
			}
		},
		"etcd creds": func(outdated bool) resource.Resource {
			return &EtcdCreds{
				InstanceID:           "database-1-n1-host-1",
				HostID:               "host-1",
				ParentID:             "database-1-n1-host-1-certificates",
				CaCert:               []byte("ca"),
				CertificatesOutdated: outdated,
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The desired state never has the certificate contents.
			desired, err := resource.ToResourceData(newResource(false))
			require.NoError(t, err)

			current, err := resource.ToResourceData(newResource(false))
			require.NoError(t, err)
			diff, err := current.Diff(desired)
			require.NoError(t, err)
			assert.Empty(t, diff)

			current, err = resource.ToResourceData(newResource(true))
			require.NoError(t, err)
			diff, err = current.Diff(desired)
			require.NoError(t, err)
			assert.NotEmpty(t, diff)
		})
	}
}
