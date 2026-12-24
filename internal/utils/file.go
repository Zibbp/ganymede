package utils

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

// Create a directory given the path
func CreateDirectory(path string) error {
	err := os.MkdirAll(path, os.ModePerm)
	if err != nil {
		return err
	}
	return nil
}

// Delete a directory given the path
func DeleteDirectory(path string) error {
	err := os.RemoveAll(path)
	if err != nil {
		return err
	}
	return nil
}

// DownloadAndSaveFile - downloads file from url to destination
func DownloadAndSaveFile(ctx context.Context, url, path string) error {
	client := &http.Client{}

	// Send GET request to the URL
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("error creating GET request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("error making GET request: %v", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Debug().Err(err).Msg("error closing response body")
		}
	}()

	// Check if the response status code is OK (200)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bad status: %s", resp.Status)
	}

	// Create the local file
	out, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("error creating file: %w", err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			log.Debug().Err(err).Msg("error closing file")
		}
	}()

	// Write the response body to the local file
	_, err = io.Copy(out, resp.Body)
	if err != nil {
		return fmt.Errorf("error writing to file: %w", err)
	}

	return nil
}

const maxDownloadSizeBytes = 5 * 1024 * 1024 // 5 MB limit for profile images and small downloads

func fetchURL(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error downloading file: %v", err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			log.Debug().Err(err).Msg("error closing response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("error downloading file: %v", resp.Status)
	}

	// Read up to maxDownloadSizeBytes+1 to detect overflow
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadSizeBytes+1))
	if err != nil {
		return nil, fmt.Errorf("error reading response body: %v", err)
	}
	if int64(len(content)) > maxDownloadSizeBytes {
		return nil, fmt.Errorf("response exceeded maximum download size of %d bytes", maxDownloadSizeBytes)
	}

	return content, nil
}

func writeIfDifferent(path string, data []byte) (bool, error) {
	// Preserve existing file permissions, default to 0644
	mode := os.FileMode(0644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode()
		// Compare contents to skip unnecessary writes
		existingContent, err := os.ReadFile(path)
		if err == nil {
			if bytes.Equal(existingContent, data) {
				return false, nil
			}
		} else {
			log.Debug().Err(err).Msg("error reading existing file, proceeding to overwrite")
		}
	}

	// Create a unique temp file in the same directory for atomic rename
	dir := filepath.Dir(path)
	tmpFile, err := os.CreateTemp(dir, filepath.Base(path)+".tmp.*")
	if err != nil {
		return false, fmt.Errorf("error creating temporary file: %v", err)
	}
	tmpPath := tmpFile.Name()

	// Ensure cleanup on any error
	defer func() {
		// If we haven't renamed yet (i.e. tmpPath still exists after an error),
		// clean up. After a successful rename this Remove is a harmless no-op error.
		if removeErr := os.Remove(tmpPath); removeErr != nil && !os.IsNotExist(removeErr) {
			log.Debug().Err(removeErr).Msg("error removing temporary file")
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		if closeErr := tmpFile.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("error closing temporary file after write failure")
		}
		return false, fmt.Errorf("error writing temporary file: %v", err)
	}

	// Flush to disk before rename
	if err := tmpFile.Sync(); err != nil {
		if closeErr := tmpFile.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("error closing temporary file after sync failure")
		}
		return false, fmt.Errorf("error syncing temporary file: %v", err)
	}

	if err := tmpFile.Chmod(mode); err != nil {
		if closeErr := tmpFile.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("error closing temporary file after chmod failure")
		}
		return false, fmt.Errorf("error setting file permissions: %v", err)
	}

	if err := tmpFile.Close(); err != nil {
		return false, fmt.Errorf("error closing temporary file: %v", err)
	}

	// Atomically rename to the final path
	if err := os.Rename(tmpPath, path); err != nil {
		return false, fmt.Errorf("error renaming temporary file: %v", err)
	}

	return true, nil
}

// DownloadFile downloads file from url to the path provided
func DownloadFile(ctx context.Context, url, path string) error {
	log.Debug().Msgf("downloading file: %s", url)
	data, err := fetchURL(ctx, url)
	if err != nil {
		return err
	}
	_, err = writeIfDifferent(path, data)
	return err
}

// DownloadFileIfChanged downloads file from url to the path provided only if the content is different
func DownloadFileIfChanged(ctx context.Context, url, path string) (bool, error) {
	log.Debug().Msgf("downloading file to check for changes: %s", url)
	data, err := fetchURL(ctx, url)
	if err != nil {
		return false, err
	}
	return writeIfDifferent(path, data)
}

func WriteJsonFile(j interface{}, path string) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}

	err = os.WriteFile(path, data, 0644)
	if err != nil {
		return err
	}
	return nil
}

// MoveFile - moves file from source to destination.
//
// os.Rename is used if possible, and falls back to copy and delete if it fails (e.g. cross-device link)
func MoveFile(ctx context.Context, source, dest string) error {
	return moveFile(ctx, source, dest, os.Rename)
}

func moveFile(ctx context.Context, source, dest string, rename func(string, string) error) error {
	// Try to rename the file first
	renameErr := rename(source, dest)
	if renameErr == nil {
		return nil
	}
	log.Debug().
		Err(renameErr).
		Str("source", source).
		Str("destination", dest).
		Msg("rename failed; falling back to copy")

	// If rename fails (e.g. cross-device link), fall back to copy and delete
	srcFile, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("failed to open source file: %w", err)
	}
	defer func() {
		if srcFile == nil {
			return
		}
		if err := srcFile.Close(); err != nil {
			log.Debug().Err(err).Msg("error closing source file")
		}
	}()

	destFile, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("failed to create destination file: %w", err)
	}
	// The source is the only copy once it is removed, so the destination is kept
	// only after it is known to be on disk.
	moved := false
	defer func() {
		if destFile != nil {
			if err := destFile.Close(); err != nil {
				log.Debug().Err(err).Msg("error closing destination file")
			}
		}
		if moved {
			return
		}
		if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
			log.Error().Err(err).Msg("error removing incomplete destination file")
		}
	}()

	// Use io.Copy with context to respect cancellation
	if _, err := io.Copy(destFile, &contextReader{ctx: ctx, r: srcFile}); err != nil {
		return fmt.Errorf("failed to copy file: %w", err)
	}

	// Close the source before attempting to remove it
	if closeErr := srcFile.Close(); closeErr != nil {
		log.Debug().Err(closeErr).Msg("error closing source file after copy")
	}
	srcFile = nil

	// On a network filesystem a write error surfaces at sync or close rather than
	// during the copy, so both are returned rather than logged.
	if err := destFile.Sync(); err != nil {
		return fmt.Errorf("failed to flush destination file: %w", err)
	}
	closeErr := destFile.Close()
	destFile = nil
	if closeErr != nil {
		return fmt.Errorf("failed to close destination file: %w", closeErr)
	}
	moved = true

	// Remove the source file
	if err := os.Remove(source); err != nil {
		return fmt.Errorf("failed to remove source file: %w", err)
	}

	return nil
}

// contextReader wraps an io.Reader with a context
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *contextReader) Read(p []byte) (n int, err error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

func CopyFile(sourcePath, destPath string) error {
	log.Debug().Msgf("moving file: %s to %s", sourcePath, destPath)
	inputFile, err := os.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("error opening file: %v", err)
	}
	outputFile, err := os.Create(destPath)
	if err != nil {
		cerr := inputFile.Close()
		if cerr != nil {
			log.Error().Err(err).Msg("error closing input file")
		}
		return fmt.Errorf("error creating file: %v", err)
	}
	defer func() {
		if err := outputFile.Close(); err != nil {
			log.Debug().Err(err).Msg("error closing output file")
		}
	}()
	_, err = io.Copy(outputFile, inputFile)
	cerr := inputFile.Close()
	if cerr != nil {
		log.Error().Err(err).Msg("error closing input file")
	}
	if err != nil {
		return fmt.Errorf("writing to output file failed: %v", err)
	}
	return nil
}

// MoveDirectory - moves directory from source to destination.
func MoveDirectory(ctx context.Context, source, dest string) error {
	// Create the destination directory
	if err := os.MkdirAll(dest, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create destination directory: %w", err)
	}

	// Walk through the source directory
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		// Check if the context has been canceled
		if err := ctx.Err(); err != nil {
			return err
		}

		if err != nil {
			return fmt.Errorf("error accessing path %q: %w", path, err)
		}

		// Compute the relative path
		relPath, err := filepath.Rel(source, path)
		if err != nil {
			return fmt.Errorf("failed to get relative path for %q: %w", path, err)
		}

		destPath := filepath.Join(dest, relPath)

		if info.IsDir() {
			// Create the directory in the destination
			return os.MkdirAll(destPath, info.Mode())
		}

		// Move the file
		if err := MoveFile(ctx, path, destPath); err != nil {
			return fmt.Errorf("failed to move file %q: %w", path, err)
		}

		return nil
	})
}

func MoveFolder(src string, dst string) error {
	// Check if the source path exists
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return err
	}

	// Create the destination directory
	err := os.MkdirAll(dst, os.ModePerm)
	if err != nil {
		return err
	}

	// Walk through the source directory and copy each file and directory
	// to the destination
	err = filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Compute the relative path of the file/directory
		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}

		// Create the destination path
		dstPath := filepath.Join(dst, relPath)

		// If the source path is a directory, create it in the destination
		if info.IsDir() {
			return os.MkdirAll(dstPath, os.ModePerm)
		}

		// Otherwise, it's a file. Open the file for reading
		srcFile, err := os.Open(path)
		if err != nil {
			return err
		}
		defer func() {
			if err := srcFile.Close(); err != nil {
				log.Debug().Msg("error closing source file")
			}
		}()

		// Open the destination file for writing
		dstFile, err := os.Create(dstPath)
		if err != nil {
			return err
		}
		defer func() {
			if err := dstFile.Close(); err != nil {
				log.Debug().Msg("error closing destination file")
			}
		}()

		// Copy the contents of the file
		_, err = io.Copy(dstFile, srcFile)
		return err
	})
	if err != nil {
		return err
	}

	// Finally, remove the source directory
	return os.RemoveAll(src)
}

func DeleteFile(path string) error {
	err := os.Remove(path)
	if err != nil {
		return err
	}
	return nil
}

func ReadLastLines(path string, lines int) ([]byte, error) {
	if lines <= 0 {
		return []byte{}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		log.Error().Err(err).Str("path", path).Msg("error opening file for last lines")
		return nil, fmt.Errorf("error reading last lines: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			log.Debug().Err(err).Str("path", path).Msg("error closing file")
		}
	}()

	last := make([]string, 0, lines)
	addLine := func(line string) {
		if len(last) < lines {
			last = append(last, line)
			return
		}
		copy(last, last[1:])
		last[len(last)-1] = line
	}

	reader := bufio.NewReader(file)
	var current strings.Builder
	const maxLineBytes = 4 * 1024 * 1024
	for {
		r, _, readErr := reader.ReadRune()
		if readErr != nil {
			if readErr == io.EOF {
				if current.Len() > 0 {
					addLine(current.String())
				}
				break
			}
			return nil, fmt.Errorf("error reading last lines: %w", readErr)
		}
		if r == '\r' || r == '\n' {
			addLine(current.String())
			current.Reset()
			continue
		}
		if current.Len() < maxLineBytes {
			current.WriteRune(r)
		}
	}
	if len(last) == 0 {
		return []byte{}, nil
	}
	return []byte(strings.Join(last, "\n") + "\n"), nil
}

func FileExists(filename string) bool {
	_, err := os.Stat(filename)
	return !os.IsNotExist(err)
}

func DirectoryExists(path string) bool {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false
	}
	return info.IsDir()
}

func ReadChatFile(path string) ([]byte, error) {

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("error reading chat file: %v", err)
	}

	return data, nil
}

func DeleteFolder(path string) error {
	err := os.RemoveAll(path)
	if err != nil {
		return fmt.Errorf("error deleting folder: %v", err)
	}
	return nil
}

// GetSizeOfDirectory calculates the total size of all files in a directory recursively.
func GetSizeOfDirectory(path string) (int64, error) {
	var size int64
	err := filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			size += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("error getting size of folder: %v", err)
	}
	return size, nil
}

func GetFreeSpaceOfDirectory(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, fmt.Errorf("error getting free space of directory: %v", err)
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

// GetTotalSpaceOfDirectory returns the total capacity in bytes of the filesystem
// containing the given path. This must be used instead of deriving capacity from
// free space plus application-tracked bytes: the volume may hold files outside of
// Ganymede's control (especially on shared NFS/SMB mounts).
func GetTotalSpaceOfDirectory(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, fmt.Errorf("error getting total space of directory: %v", err)
	}
	return int64(stat.Blocks) * int64(stat.Bsize), nil
}
