package utils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrInvalidPath indicates a path failed local-file containment validation.
var ErrInvalidPath = errors.New("invalid path")

var pathSchemePrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// ArchiveFolderNameFromRoot derives the trusted archive folder name from an
// archive root stored below videosDir. Archive roots are structured as
// {VIDEOS_DIR}/{channelFolder}/{archiveFolder...}; the returned name is the
// archive folder path without the channel directory.
func ArchiveFolderNameFromRoot(archiveRoot, videosDir string) (string, error) {
	if strings.TrimSpace(archiveRoot) == "" || strings.TrimSpace(videosDir) == "" {
		return "", fmt.Errorf("%w: archive root and videos directory are required", ErrInvalidPath)
	}
	absRoot, err := filepath.Abs(filepath.Clean(archiveRoot))
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve archive directory %q: %v", ErrInvalidPath, archiveRoot, err)
	}
	absVideos, err := filepath.Abs(filepath.Clean(videosDir))
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve videos directory %q: %v", ErrInvalidPath, videosDir, err)
	}
	rel, err := filepath.Rel(absVideos, absRoot)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: archive directory %q must be inside the videos directory", ErrInvalidPath, archiveRoot)
	}
	parts := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	if len(parts) < 2 {
		return "", fmt.Errorf("%w: archive directory %q must be inside a channel and archive folder", ErrInvalidPath, archiveRoot)
	}
	folderName := filepath.Join(parts[1:]...)
	if folderName == "" || folderName == "." || folderName == ".." || strings.HasPrefix(folderName, ".."+string(filepath.Separator)) || filepath.IsAbs(folderName) {
		return "", fmt.Errorf("%w: invalid archive folder name", ErrInvalidPath)
	}
	return folderName, nil
}

// ValidatePathWithinRoots verifies that path is a local filesystem path
// strictly contained within one of allowedRoots. URLs and other protocol-style
// inputs are rejected, as are paths that escape a root lexically or through a
// symlink.
func ValidatePathWithinRoots(path string, allowedRoots ...string) error {
	_, err := resolveValidatedPathWithinRoots(path, allowedRoots...)
	return err
}

// ResolvePathWithinRoots verifies path containment and returns the
// symlink-resolved absolute path.
func ResolvePathWithinRoots(path string, allowedRoots ...string) (string, error) {
	return resolveValidatedPathWithinRoots(path, allowedRoots...)
}

func resolveValidatedPathWithinRoots(path string, allowedRoots ...string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: path is empty", ErrInvalidPath)
	}
	if strings.Contains(path, "://") || pathSchemePrefix.MatchString(path) {
		return "", fmt.Errorf("%w: %q is not a local file path", ErrInvalidPath, path)
	}
	for _, component := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if component == ".." {
			return "", fmt.Errorf("%w: %q contains a parent directory component", ErrInvalidPath, path)
		}
	}

	absPath, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve %q: %v", ErrInvalidPath, path, err)
	}

	absRoots := make([]string, 0, len(allowedRoots))
	for _, root := range allowedRoots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			return "", fmt.Errorf("%w: cannot resolve allowed directory %q: %v", ErrInvalidPath, root, err)
		}
		absRoots = append(absRoots, absRoot)
	}
	if len(absRoots) == 0 {
		return "", fmt.Errorf("%w: no allowed directories configured", ErrInvalidPath)
	}

	resolvedRoots := make([]string, 0, len(absRoots))
	for _, root := range absRoots {
		resolvedRoot, err := resolvePathWithSymlinks(root)
		if err != nil {
			return "", fmt.Errorf("%w: cannot resolve allowed directory %q: %v", ErrInvalidPath, root, err)
		}
		resolvedRoots = append(resolvedRoots, resolvedRoot)
	}

	// Reject obvious lexical escapes before resolving the target path.
	lexicalMatch := false
	for _, root := range absRoots {
		if isStrictlyWithin(root, absPath) {
			lexicalMatch = true
			break
		}
	}
	if !lexicalMatch {
		for _, root := range resolvedRoots {
			if isStrictlyWithin(root, absPath) {
				lexicalMatch = true
				break
			}
		}
	}
	if !lexicalMatch {
		return "", fmt.Errorf("%w: %q is outside allowed directories", ErrInvalidPath, path)
	}

	resolvedPath, err := resolvePathWithSymlinks(absPath)
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve %q: %v", ErrInvalidPath, path, err)
	}

	for _, root := range resolvedRoots {
		if isStrictlyWithin(root, resolvedPath) {
			return resolvedPath, nil
		}
	}

	return "", fmt.Errorf("%w: %q resolves outside allowed directories", ErrInvalidPath, path)
}

func isStrictlyWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// resolvePathWithSymlinks resolves symlinks for the deepest existing ancestor
// of path and appends the remaining components. This also catches dangling
// symlinks as invalid because EvalSymlinks fails for them.
func resolvePathWithSymlinks(path string) (string, error) {
	current := path
	var suffix []string

	for {
		_, err := os.Lstat(current)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			current = resolved
			for i := len(suffix) - 1; i >= 0; i-- {
				current = filepath.Join(current, suffix[i])
			}
			return filepath.Clean(current), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}

		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}
