package etcd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteFileIfChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ca.crt")

	require.NoError(t, writeFileIfChanged(path, []byte("one"), 0o644))
	assertFile(t, path, "one", 0o644)

	// Unchanged contents leave the file alone.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(path, old, old))
	require.NoError(t, writeFileIfChanged(path, []byte("one"), 0o644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, info.ModTime().Equal(old), "expected the file to be left alone")

	require.NoError(t, writeFileIfChanged(path, []byte("two"), 0o600))
	assertFile(t, path, "two", 0o600)

	// No temporary files are left behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func assertFile(t *testing.T, path, contents string, mode os.FileMode) {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, contents, string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, mode, info.Mode().Perm())
}
