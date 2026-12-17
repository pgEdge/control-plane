package restart_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/pgEdge/control-plane/server/internal/restart"
)

const reexecRunsEnv = "RESTART_TEST_REEXEC_RUNS"

// TestReexec runs this test binary as a child process that re-executes itself
// once, and checks that both runs have the same process ID.
func TestReexec(t *testing.T) {
	if runs, ok := os.LookupEnv(reexecRunsEnv); ok {
		fmt.Printf("pid=%d\n", os.Getpid())
		if runs == "0" {
			require.NoError(t, os.Setenv(reexecRunsEnv, "1"))
			// Reexec only returns on failure.
			t.Fatal(restart.Reexec())
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestReexec$")
	cmd.Env = append(os.Environ(), reexecRunsEnv+"=0")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	var pids []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "pid=") {
			pids = append(pids, line)
		}
	}
	require.Len(t, pids, 2, string(out))
	assert.Equal(t, fmt.Sprintf("pid=%d", cmd.Process.Pid), pids[0])
	assert.Equal(t, pids[0], pids[1])
}
