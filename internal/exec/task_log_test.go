package exec

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskLogRecordsAttemptHeaderAndError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	logFile, err := openTaskLog(dir, "video-id", "video", "task_video_download")
	require.NoError(t, err)
	logFile.finish(errors.New("failed to get video quality options"))

	content, err := os.ReadFile(filepath.Join(dir, "video-id-video.log"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")

	header := strings.Fields(lines[0])
	require.Len(t, header, 5)
	require.Equal(t, "===", header[0])
	require.True(t, strings.HasSuffix(header[1], "Z"))
	_, err = time.Parse(time.RFC3339, header[1])
	require.NoError(t, err)
	require.Equal(t, "task_video_download", header[2])
	require.Equal(t, "attempt", header[3])
	require.Equal(t, "===", header[4])
	require.Contains(t, string(content), "error: failed to get video quality options")
}

func TestTaskLogTruncatesPreviousAttempt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	first, err := openTaskLog(dir, "video-id", "video", "task_video_download")
	require.NoError(t, err)
	_, err = first.file.WriteString("stale output\n")
	require.NoError(t, err)
	first.finish(nil)

	second, err := openTaskLog(dir, "video-id", "video", "task_video_download")
	require.NoError(t, err)
	second.finish(errors.New("second attempt failed"))

	content, err := os.ReadFile(filepath.Join(dir, "video-id-video.log"))
	require.NoError(t, err)
	require.NotContains(t, string(content), "stale output")
	require.Equal(t, 1, strings.Count(string(content), "=== "))
	require.Contains(t, string(content), "error: second attempt failed")
}
