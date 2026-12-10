package swarm

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/docker/docker/pkg/stdcopy"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestImageOpenSSLVersionDetection(t *testing.T) {
	t.Run("cached images are served while another image is detected", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		o := &Orchestrator{
			logger:          zerolog.Nop(),
			openSSLVersions: map[string]*ds.Version{"cached:1": ds.MustParseVersion("3.5.9")},
			detectImageOpenSSL: func(context.Context, string) (string, error) {
				close(started)
				<-release
				return "3.5.1", nil
			},
		}

		detected := make(chan *ds.Version)
		go func() { detected <- o.imageOpenSSLVersion(context.Background(), "new:1") }()
		<-started

		cached := make(chan *ds.Version)
		go func() { cached <- o.imageOpenSSLVersion(context.Background(), "cached:1") }()
		select {
		case version := <-cached:
			assert.Equal(t, ds.MustParseVersion("3.5.9"), version)
		case <-time.After(5 * time.Second):
			t.Fatal("the cached image waited for another image's detection")
		}

		close(release)
		assert.Equal(t, ds.MustParseVersion("3.5.1"), <-detected)
	})

	t.Run("detected versions are cached", func(t *testing.T) {
		calls := 0
		o := &Orchestrator{
			logger: zerolog.Nop(),
			detectImageOpenSSL: func(context.Context, string) (string, error) {
				calls++
				return "3.5.1\n", nil
			},
		}
		assert.Equal(t, ds.MustParseVersion("3.5.1"), o.imageOpenSSLVersion(context.Background(), "new:1"))
		assert.Equal(t, ds.MustParseVersion("3.5.1"), o.imageOpenSSLVersion(context.Background(), "new:1"))
		assert.Equal(t, 1, calls)
	})

	t.Run("failures aren't cached", func(t *testing.T) {
		calls := 0
		o := &Orchestrator{
			logger: zerolog.Nop(),
			detectImageOpenSSL: func(context.Context, string) (string, error) {
				calls++
				return "", errors.New("container exited with status code 127")
			},
		}
		assert.Nil(t, o.imageOpenSSLVersion(context.Background(), "new:1"))
		assert.Nil(t, o.imageOpenSSLVersion(context.Background(), "new:1"))
		assert.Equal(t, 2, calls)
	})
}
