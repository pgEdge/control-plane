package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-co-op/gocron"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/cluster"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/task"
	"github.com/pgEdge/control-plane/server/internal/workflows"
)

type fakeCerts struct {
	needed bool
	// urgent puts the CA in the last quarter of its lifetime.
	urgent bool
	err    error
}

func (f *fakeCerts) CARotationStatus(_ context.Context, now time.Time) (certificates.RotationStatus, error) {
	// A 100-day CA that's 60 days old, or 90 days old when urgent.
	age := 60 * 24 * time.Hour
	if f.urgent {
		age = 90 * 24 * time.Hour
	}
	notBefore := now.Add(-age)
	return certificates.RotationStatus{
		NeedsRotation: f.needed,
		NotBefore:     notBefore,
		NotAfter:      notBefore.Add(100 * 24 * time.Hour),
	}, f.err
}

// lastLogEntry returns the last JSON log entry written to buf.
func lastLogEntry(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()

	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	require.NotEmpty(t, lines[len(lines)-1], "expected a log entry")
	var entry map[string]any
	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &entry))
	return entry
}

type fakeHosts struct{ err error }

func (f *fakeHosts) CheckRotationReady(context.Context) ([]*host.Host, error) {
	return nil, f.err
}

type fakeDatabases struct{ dbs []*database.Database }

func (f *fakeDatabases) GetDatabases(context.Context) ([]*database.Database, error) {
	return f.dbs, nil
}

type fakeClusters struct{}

func (f *fakeClusters) Get(context.Context) (*cluster.StoredCluster, error) {
	return &cluster.StoredCluster{ID: "test-cluster"}, nil
}

type fakeWorkflows struct {
	err       error
	clusterID string
	calls     int
}

func (f *fakeWorkflows) RotateCA(_ context.Context, clusterID string) (*task.Task, error) {
	f.calls++
	f.clusterID = clusterID
	if f.err != nil {
		return nil, f.err
	}
	return &task.Task{TaskID: uuid.New()}, nil
}

func TestRotateCAIfNeeded(t *testing.T) {
	ctx := context.Background()
	available := []*database.Database{{DatabaseID: "db1", RawState: database.DatabaseStateAvailable}}

	for _, tc := range []struct {
		name          string
		certs         *fakeCerts
		hostsErr      error
		dbs           []*database.Database
		workflowsErr  error
		expectedCalls int
		expectedErr   bool
		// expectedLevel is the level of the last log entry, if set.
		expectedLevel string
		// expectedExpiry is whether the last log entry has the CA's expiry.
		expectedExpiry bool
	}{
		{
			name:  "CA is current",
			certs: &fakeCerts{needed: false},
		},
		{
			name:        "CA check fails",
			certs:       &fakeCerts{err: errors.New("boom")},
			expectedErr: true,
		},
		{
			name:           "host unreachable",
			certs:          &fakeCerts{needed: true},
			hostsErr:       fmt.Errorf("%w: host-1", host.ErrHostUnreachable),
			expectedLevel:  "warn",
			expectedExpiry: true,
		},
		{
			name:           "host unreachable near expiry",
			certs:          &fakeCerts{needed: true, urgent: true},
			hostsErr:       fmt.Errorf("%w: host-1", host.ErrHostUnreachable),
			expectedLevel:  "error",
			expectedExpiry: true,
		},
		{
			name:           "partially upgraded",
			certs:          &fakeCerts{needed: true},
			hostsErr:       fmt.Errorf("%w: host-1", host.ErrPartiallyUpgraded),
			expectedLevel:  "warn",
			expectedExpiry: true,
		},
		{
			name:        "host check fails",
			certs:       &fakeCerts{needed: true},
			hostsErr:    errors.New("boom"),
			expectedErr: true,
		},
		{
			name:  "database not modifiable",
			certs: &fakeCerts{needed: true},
			dbs: []*database.Database{
				{DatabaseID: "db1", RawState: database.DatabaseStateAvailable},
				{DatabaseID: "db2", RawState: database.DatabaseStateModifying},
			},
			expectedLevel:  "warn",
			expectedExpiry: true,
		},
		{
			name:  "database not modifiable near expiry",
			certs: &fakeCerts{needed: true, urgent: true},
			dbs: []*database.Database{
				{DatabaseID: "db1", RawState: database.DatabaseStateModifying},
			},
			expectedLevel:  "error",
			expectedExpiry: true,
		},
		{
			name:           "rotation already in progress",
			certs:          &fakeCerts{needed: true},
			dbs:            available,
			workflowsErr:   workflows.ErrDuplicateWorkflow,
			expectedCalls:  1,
			expectedLevel:  "info",
			expectedExpiry: true,
		},
		{
			name:           "rotation already in progress near expiry",
			certs:          &fakeCerts{needed: true, urgent: true},
			dbs:            available,
			workflowsErr:   workflows.ErrDuplicateWorkflow,
			expectedCalls:  1,
			expectedLevel:  "error",
			expectedExpiry: true,
		},
		{
			name:          "rotation fails to start",
			certs:         &fakeCerts{needed: true},
			dbs:           available,
			workflowsErr:  errors.New("boom"),
			expectedCalls: 1,
			expectedErr:   true,
		},
		{
			name:          "starts rotation",
			certs:         &fakeCerts{needed: true},
			dbs:           available,
			expectedCalls: 1,
			expectedLevel: "info",
		},
		{
			name:          "starts rotation near expiry",
			certs:         &fakeCerts{needed: true, urgent: true},
			dbs:           available,
			expectedCalls: 1,
			expectedLevel: "info",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf := &fakeWorkflows{err: tc.workflowsErr}
			deps := caRotationDeps{
				certs:     tc.certs,
				hosts:     &fakeHosts{err: tc.hostsErr},
				databases: &fakeDatabases{dbs: tc.dbs},
				clusters:  &fakeClusters{},
				workflows: wf,
			}

			var buf bytes.Buffer
			err := rotateCAIfNeeded(ctx, zerolog.New(&buf), deps, time.Now())
			if tc.expectedErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.expectedCalls, wf.calls)
			if tc.expectedCalls > 0 {
				assert.Equal(t, "test-cluster", wf.clusterID)
			}
			if tc.expectedLevel != "" {
				entry := lastLogEntry(t, &buf)
				assert.Equal(t, tc.expectedLevel, entry["level"])
				_, hasExpiry := entry["ca_expires_at"]
				assert.Equal(t, tc.expectedExpiry, hasExpiry)
			}
		})
	}
}

func TestCertificateRotationJob(t *testing.T) {
	job := CertificateRotationJob("0 3 * * *")
	require.NoError(t, validateScheduledJob(job))

	_, err := gocron.NewScheduler(time.UTC).Cron(job.CronExpr).Do(func() {})
	assert.NoError(t, err)
}
