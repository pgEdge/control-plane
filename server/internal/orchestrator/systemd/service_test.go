package systemd

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/database"
)

func TestServiceServing(t *testing.T) {
	serverPort := func(t *testing.T, status int) int {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		t.Cleanup(srv.Close)
		_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
		require.NoError(t, err)
		port, err := strconv.Atoi(portStr)
		require.NoError(t, err)
		return port
	}

	t.Run("ok", func(t *testing.T) {
		assert.NoError(t, serviceServing(t.Context(), "postgrest", serverPort(t, http.StatusOK)))
	})
	t.Run("client error still means serving", func(t *testing.T) {
		assert.NoError(t, serviceServing(t.Context(), "postgrest", serverPort(t, http.StatusUnauthorized)))
	})
	t.Run("server error", func(t *testing.T) {
		assert.EqualError(t, serviceServing(t.Context(), "postgrest", serverPort(t, http.StatusServiceUnavailable)),
			"service responded with status 503")
	})
	t.Run("not listening", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := l.Addr().(*net.TCPAddr).Port
		require.NoError(t, l.Close())

		assert.Error(t, serviceServing(t.Context(), "postgrest", port))
	})
	t.Run("mcp requests its health endpoint", func(t *testing.T) {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
		}))
		t.Cleanup(srv.Close)
		port := srv.Listener.Addr().(*net.TCPAddr).Port

		assert.NoError(t, serviceServing(t.Context(), "mcp", port))
		assert.Equal(t, "/health", path)
	})
	t.Run("mcp client error isn't serving", func(t *testing.T) {
		assert.EqualError(t, serviceServing(t.Context(), "mcp", serverPort(t, http.StatusNotFound)),
			"service responded with status 404")
	})
	t.Run("rag requests its health endpoint", func(t *testing.T) {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
		}))
		t.Cleanup(srv.Close)
		port := srv.Listener.Addr().(*net.TCPAddr).Port

		assert.NoError(t, serviceServing(t.Context(), "rag", port))
		assert.Equal(t, "/v1/health", path)
	})
	t.Run("rag client error isn't serving", func(t *testing.T) {
		assert.EqualError(t, serviceServing(t.Context(), "rag", serverPort(t, http.StatusNotFound)),
			"service responded with status 404")
	})
	t.Run("unknown service type", func(t *testing.T) {
		assert.EqualError(t, serviceServing(t.Context(), "unknown", serverPort(t, http.StatusOK)),
			`no health check for service type "unknown"`)
	})
}

func TestServiceHealthCheckTimeouts(t *testing.T) {
	// The RAG health endpoint pings every pipeline's providers, which can
	// take about 10 seconds.
	assert.Equal(t, ragHealthCheckTimeout, serviceHealthChecks["rag"].timeout)
	assert.Greater(t, serviceHealthChecks["rag"].timeout, 10*time.Second)
	assert.Equal(t, serviceHealthCheckTimeout, serviceHealthChecks["mcp"].timeout)
	assert.Equal(t, serviceHealthCheckTimeout, serviceHealthChecks["postgrest"].timeout)

	// The deploy-time readiness check wraps the health check, so it must
	// not cut any health check short.
	for serviceType, check := range serviceHealthChecks {
		assert.Greater(t, serviceInstanceStatusTimeout, check.timeout, serviceType)
	}
}

func TestCheckInstalledServiceVersion(t *testing.T) {
	installed := map[string]string{"postgrest": "14.18"}
	for _, tc := range []struct {
		name            string
		svc             *database.ServiceSpec
		probeErr        error
		expectedVersion string
		expectedErr     string
	}{
		{
			name:            "latest",
			svc:             &database.ServiceSpec{ServiceType: "postgrest", Version: "latest"},
			expectedVersion: "14.18",
		},
		{
			name:            "matching version",
			svc:             &database.ServiceSpec{ServiceType: "postgrest", Version: "14.18"},
			expectedVersion: "14.18",
		},
		{
			name:        "different version",
			svc:         &database.ServiceSpec{ServiceType: "postgrest", Version: "14.5"},
			expectedErr: "postgrest version 14.18 is installed on this host, but version 14.5 was requested",
		},
		{
			name:        "not installed",
			svc:         &database.ServiceSpec{ServiceType: "mcp", Version: "latest"},
			expectedErr: "mcp is not installed on this host. install the pgedge-postgres-mcp package",
		},
		{
			name:        "not installed without a known package",
			svc:         &database.ServiceSpec{ServiceType: "other", Version: "latest"},
			expectedErr: "other is not installed on this host",
		},
		{
			name:        "probe failure",
			svc:         &database.ServiceSpec{ServiceType: "rag", Version: "latest"},
			probeErr:    errors.New("boom"),
			expectedErr: "failed to get installed service versions: boom",
		},
		{
			name:            "probe failure for another service",
			svc:             &database.ServiceSpec{ServiceType: "postgrest", Version: "latest"},
			probeErr:        errors.New("boom"),
			expectedVersion: "14.18",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version, err := checkInstalledServiceVersion(tc.svc, installed, tc.probeErr)
			if tc.expectedErr != "" {
				assert.EqualError(t, err, tc.expectedErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expectedVersion, version)
		})
	}
}

func TestValidateServiceSpecs(t *testing.T) {
	const postgrestPath = "/usr/bin/postgrest"

	fsys := afero.NewMemMapFs()
	require.NoError(t, afero.WriteFile(fsys, postgrestPath, nil, 0o755))
	probe, err := NewInstalledVersionsProbe(
		func(_ context.Context, stdout, _ io.Writer, _ string, _ ...string) error {
			_, err := stdout.Write([]byte("PostgREST 14.18\n"))
			return err
		},
		fsys,
		config.SystemD{OSFamily: config.OSFamilyRedHat, PostgRESTPath: postgrestPath},
	)
	require.NoError(t, err)
	o := &Orchestrator{versionsProbe: probe}

	versions, errs := o.ValidateServiceSpecs(t.Context(), []*database.ServiceSpec{
		{ServiceID: "api", ServiceType: "postgrest", Version: "latest"},
		{ServiceID: "old-api", ServiceType: "postgrest", Version: "14.5"},
		{ServiceID: "mcp-server", ServiceType: "mcp", Version: "latest"},
		{ServiceID: "rag", ServiceType: "rag", Version: "latest"},
	})
	assert.Equal(t, []string{
		`service "old-api": postgrest version 14.18 is installed on this host, but version 14.5 was requested`,
		`service "mcp-server": mcp is not installed on this host. install the pgedge-postgres-mcp package`,
		`service "rag": rag is not installed on this host. install the pgedge-rag-server2 package`,
	}, errs)
	assert.Equal(t, map[string]string{"api": "14.18"}, versions)
}
