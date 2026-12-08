package swarm

import (
	"bytes"
	"context"
	"testing"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/ds"
)

func TestParseImageOpenSSLVersion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		output   string
		expected *ds.Version
		err      string
	}{
		{name: "version", output: "3.5.1", expected: ds.MustParseVersion("3.5.1")},
		{name: "surrounding whitespace", output: "\n3.5.9\n", expected: ds.MustParseVersion("3.5.9")},
		{name: "empty", output: "", err: "unexpected openssl version output"},
		{
			// rpm prints this to stdout when no package owns the library.
			name:   "not owned by a package",
			output: "file /usr/local/lib64/libssl.so.3 is not owned by any package",
			err:    "unexpected openssl version output",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := parseImageOpenSSLVersion(tc.output)
			if tc.err != "" {
				assert.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestImageOpenSSLVersion(t *testing.T) {
	o := &Orchestrator{openSSLVersions: map[string]*ds.Version{
		"ghcr.io/pgedge/pgedge-postgres:18.7-spock5.0.15-standard-1": ds.MustParseVersion("3.5.9"),
	}}

	t.Run("cached", func(t *testing.T) {
		actual := o.imageOpenSSLVersion(context.Background(), "ghcr.io/pgedge/pgedge-postgres:18.7-spock5.0.15-standard-1")
		assert.Equal(t, ds.MustParseVersion("3.5.9"), actual)

		// Callers get a copy, so they can't change the cached version.
		actual.Components[0] = 99
		assert.Equal(t, ds.MustParseVersion("3.5.9"), o.openSSLVersions["ghcr.io/pgedge/pgedge-postgres:18.7-spock5.0.15-standard-1"])
	})

	t.Run("not cached without docker", func(t *testing.T) {
		assert.Nil(t, o.imageOpenSSLVersion(context.Background(), "example.com/my-postgres:dev"))
	})
}

func TestInstanceImage(t *testing.T) {
	o := &Orchestrator{
		versions: newTestVersions(t, config.Config{
			DockerSwarm: config.DockerSwarm{ImageRepositoryHost: "ghcr.io/pgedge"},
		}),
	}
	version := ds.MustParsePgEdgeVersion("18.7", "5")
	manifested, err := o.versions.GetImages(version)
	require.NoError(t, err)

	t.Run("manifest image", func(t *testing.T) {
		spec := &database.InstanceSpec{PgEdgeVersion: version}
		actual, err := o.instanceImage(spec)
		require.NoError(t, err)
		assert.Equal(t, manifested.PgEdgeImage, actual)
		// Unlike resolveInstanceImages, the spec isn't changed.
		assert.Nil(t, spec.OrchestratorOpts)
	})

	t.Run("resolved image", func(t *testing.T) {
		spec := &database.InstanceSpec{
			PgEdgeVersion: version,
			OrchestratorOpts: &database.OrchestratorOpts{Swarm: &database.SwarmOpts{
				ResolvedImage: "ghcr.io/pgedge/pgedge-postgres:18.6-spock5.0.13-standard-1",
			}},
		}
		actual, err := o.instanceImage(spec)
		require.NoError(t, err)
		assert.Equal(t, "ghcr.io/pgedge/pgedge-postgres:18.6-spock5.0.13-standard-1", actual)
	})

	t.Run("custom image", func(t *testing.T) {
		spec := &database.InstanceSpec{
			PgEdgeVersion: version,
			OrchestratorOpts: &database.OrchestratorOpts{Swarm: &database.SwarmOpts{
				Image: "example.com/my-postgres:dev",
			}},
		}
		actual, err := o.instanceImage(spec)
		require.NoError(t, err)
		assert.Equal(t, "example.com/my-postgres:dev", actual)
	})
}

func TestDemuxContainerLogs(t *testing.T) {
	// Write the logs the way Docker multiplexes them for a container without
	// a TTY.
	var logs bytes.Buffer
	_, err := stdcopy.NewStdWriter(&logs, stdcopy.Stdout).Write([]byte("3.5.9"))
	require.NoError(t, err)
	_, err = stdcopy.NewStdWriter(&logs, stdcopy.Stderr).Write([]byte("a warning"))
	require.NoError(t, err)

	stdout, err := demuxContainerLogs(&logs)
	require.NoError(t, err)
	assert.Equal(t, "3.5.9", stdout)
}
