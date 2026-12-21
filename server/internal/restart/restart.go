// Package restart lets a workflow ask this Control Plane server to restart in
// place, for example so that it loads a new CA bundle.
package restart

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/samber/do"
)

// ExitCode is the exit code used when Reexec fails. It's non-zero so that a
// supervisor configured to restart on failure, such as Docker Swarm's default
// restart policy or systemd's Restart=on-failure, can still restart the server.
const ExitCode = 75 // EX_TEMPFAIL

// ErrRequested is produced when a restart is requested. The server shuts down
// gracefully and then calls Reexec.
var ErrRequested = errors.New("restart requested")

// Reexec replaces this process with a new run of the same executable, with the
// same arguments and environment. The process ID stays the same, so the
// supervisor doesn't see an exit and its restart policy doesn't matter. Go
// opens files and sockets with close-on-exec, so ports and etcd's data files
// are released even if the shutdown timed out. Reexec only returns on failure.
func Reexec() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("failed to find executable: %w", err)
	}
	if err := syscall.Exec(exe, os.Args, os.Environ()); err != nil {
		return fmt.Errorf("failed to exec %s: %w", exe, err)
	}
	return nil
}

// startedAt is when this process started.
var startedAt = time.Now()

// StartedAt returns when this process started.
func StartedAt() time.Time {
	return startedAt
}

type Requester struct {
	errCh chan error
}

func NewRequester() *Requester {
	return &Requester{errCh: make(chan error, 1)}
}

func Provide(i *do.Injector) {
	do.Provide(i, func(_ *do.Injector) (*Requester, error) {
		return NewRequester(), nil
	})
}

// Request shuts the server down after the given delay. The delay lets the
// caller, such as a workflow activity, finish before the server shuts down.
func (r *Requester) Request(delay time.Duration) {
	time.AfterFunc(delay, func() {
		select {
		case r.errCh <- ErrRequested:
		default:
		}
	})
}

func (r *Requester) Error() <-chan error {
	return r.errCh
}
