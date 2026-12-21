package exec

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog/log"
)

type taskLog struct {
	file *os.File
	path string
}

// openTaskLog truncates the previous attempt and writes a header so setup
// failures still leave a reason.
func openTaskLog(logsDir, videoID, logType, taskName string) (*taskLog, error) {
	if logsDir != "" {
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			return nil, fmt.Errorf("create logs directory: %w", err)
		}
	}
	path := filepath.Join(logsDir, fmt.Sprintf("%s-%s.log", videoID, logType))
	file, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("open task log %s: %w", path, err)
	}
	if _, err := fmt.Fprintf(file, "=== %s %s attempt ===\n", time.Now().UTC().Format(time.RFC3339), taskName); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("write task log header: %w", err)
	}
	return &taskLog{file: file, path: path}, nil
}

// finish records the returned error, then closes the log.
func (l *taskLog) finish(taskErr error) {
	if taskErr != nil {
		if _, err := fmt.Fprintf(l.file, "\nerror: %v\n", taskErr); err != nil {
			log.Debug().Err(err).Msg("failed to write task log error")
		}
	}
	if err := l.file.Close(); err != nil {
		log.Debug().Err(err).Msg("failed to close task log")
	}
}
