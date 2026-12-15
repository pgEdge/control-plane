package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/pgEdge/control-plane/api/apiv1/gen/control_plane"
	"github.com/pgEdge/control-plane/client"
)

const (
	testTaskID  = "019b1e2a-5f6b-7c8d-9e0f-1a2b3c4d5e6f"
	testEntryID = "3c875a27-f6a6-4c1c-ba5f-6972fb1fc348"
)

// fakeServer serves the endpoints that the cluster task methods use. While
// healthy returns false, its version endpoint fails, so the client doesn't
// pick it as a live server.
type fakeServer struct {
	healthy func() bool
	task    func() map[string]any
	taskLog func(afterEntryID string) map[string]any
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/v1/version":
		if f.healthy != nil && !f.healthy() {
			w.WriteHeader(http.StatusInternalServerError)
			writeJSON(w, map[string]any{"name": "server_error", "message": "unhealthy"})
			return
		}
		writeJSON(w, map[string]any{
			"version":       "v0.0.0",
			"revision":      "test",
			"revision_time": "2026-12-14T17:24:28Z",
			"arch":          "arm64",
		})
	case strings.HasSuffix(r.URL.Path, "/logs"):
		writeJSON(w, f.taskLog(r.URL.Query().Get("after_entry_id")))
	case strings.HasPrefix(r.URL.Path, "/v1/cluster/tasks/"):
		if f.task == nil {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]any{"name": "not_found", "message": "task not found"})
			return
		}
		writeJSON(w, f.task())
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func clusterTask(status string) map[string]any {
	return map[string]any{
		"scope":      "cluster",
		"entity_id":  "test-cluster",
		"task_id":    testTaskID,
		"created_at": "2026-12-14T17:24:28Z",
		"type":       "rotate_ca",
		"status":     status,
	}
}

func clusterTaskLog(status, lastEntryID string, messages ...string) map[string]any {
	entries := make([]map[string]any, len(messages))
	for i, m := range messages {
		entries[i] = map[string]any{"timestamp": "2026-12-14T17:24:28Z", "message": m}
	}
	log := map[string]any{
		"scope":       "cluster",
		"entity_id":   "test-cluster",
		"task_id":     testTaskID,
		"task_status": status,
		"entries":     entries,
	}
	if lastEntryID != "" {
		log["last_entry_id"] = lastEntryID
	}
	return log
}

func newMultiClient(t *testing.T, servers ...*httptest.Server) *client.MultiServerClient {
	t.Helper()

	configs := make([]client.ServerConfig, len(servers))
	for i, s := range servers {
		u, err := url.Parse(s.URL)
		require.NoError(t, err)
		configs[i] = client.NewHTTPServerConfig(s.URL, u)
	}
	c, err := client.NewMultiServerClient(configs...)
	require.NoError(t, err)

	return c
}

// stopAfter returns a function that counts calls and, on the nth, stops srv in
// the background and marks it down. Stopping it in the background lets the
// in-flight request finish, so the client sees the failure on its next
// request, like a server that restarts between polls.
func stopAfter(n int64, srv **httptest.Server, down *atomic.Bool) func() {
	var calls atomic.Int64
	var once sync.Once
	return func() {
		if calls.Add(1) == n {
			once.Do(func() {
				go func() {
					(*srv).Close()
					down.Store(true)
				}()
			})
		}
	}
}

func TestMultiServerClientWaitForClusterTask(t *testing.T) {
	t.Run("fails over when the server goes down", func(t *testing.T) {
		var firstDown atomic.Bool
		var first *httptest.Server
		stop := stopAfter(2, &first, &firstDown)
		first = httptest.NewServer(&fakeServer{
			task: func() map[string]any {
				stop()
				return clusterTask("running")
			},
		})
		t.Cleanup(first.Close)

		// The second server is unhealthy until the first goes down, so that
		// the client starts on the first.
		second := httptest.NewServer(&fakeServer{
			healthy: firstDown.Load,
			task:    func() map[string]any { return clusterTask("completed") },
		})
		t.Cleanup(second.Close)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		task, err := newMultiClient(t, first, second).WaitForClusterTask(ctx, &api.GetClusterTaskPayload{TaskID: testTaskID})
		require.NoError(t, err)
		assert.Equal(t, "completed", task.Status)
		assert.True(t, firstDown.Load(), "expected the first server to have gone down")
	})

	t.Run("returns API errors without failing over", func(t *testing.T) {
		srv := httptest.NewServer(&fakeServer{})
		t.Cleanup(srv.Close)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		_, err := newMultiClient(t, srv).WaitForClusterTask(ctx, &api.GetClusterTaskPayload{TaskID: testTaskID})
		assert.ErrorIs(t, err, client.ErrNotFound)
	})

	t.Run("fails when no server is live at the start", func(t *testing.T) {
		srv := httptest.NewServer(&fakeServer{healthy: func() bool { return false }})
		t.Cleanup(srv.Close)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		_, err := newMultiClient(t, srv).WaitForClusterTask(ctx, &api.GetClusterTaskPayload{TaskID: testTaskID})
		assert.ErrorIs(t, err, client.ErrNoHealthyServers)
	})

	t.Run("stops waiting when the context ends", func(t *testing.T) {
		var down atomic.Bool
		var srv *httptest.Server
		stop := stopAfter(1, &srv, &down)
		srv = httptest.NewServer(&fakeServer{
			task: func() map[string]any {
				stop()
				return clusterTask("running")
			},
		})
		t.Cleanup(srv.Close)

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		_, err := newMultiClient(t, srv).WaitForClusterTask(ctx, &api.GetClusterTaskPayload{TaskID: testTaskID})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestMultiServerClientFollowClusterTask(t *testing.T) {
	var firstDown atomic.Bool
	var first *httptest.Server
	stop := stopAfter(1, &first, &firstDown)
	first = httptest.NewServer(&fakeServer{
		taskLog: func(string) map[string]any {
			stop()
			return clusterTaskLog("running", testEntryID, "first")
		},
	})
	t.Cleanup(first.Close)

	var afterEntryIDs []string
	var mu sync.Mutex
	second := httptest.NewServer(&fakeServer{
		healthy: firstDown.Load,
		taskLog: func(afterEntryID string) map[string]any {
			mu.Lock()
			afterEntryIDs = append(afterEntryIDs, afterEntryID)
			mu.Unlock()
			if afterEntryID == testEntryID {
				return clusterTaskLog("completed", "", "second")
			}
			// Resuming from the start would repeat the first entry.
			return clusterTaskLog("completed", "", "first", "second")
		},
	})
	t.Cleanup(second.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var messages []string
	err := newMultiClient(t, first, second).FollowClusterTask(ctx,
		&api.GetClusterTaskLogPayload{TaskID: testTaskID},
		func(e *api.TaskLogEntry) { messages = append(messages, e.Message) },
	)
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "second"}, messages)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{testEntryID}, afterEntryIDs)
}
