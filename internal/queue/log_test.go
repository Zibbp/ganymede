package queue

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadLogTailMissingFile(t *testing.T) {
	t.Parallel()

	data, err := readLogTail(filepath.Join(t.TempDir(), "missing.log"))
	require.NoError(t, err)
	require.Equal(t, "No log output yet.", string(data))
}
