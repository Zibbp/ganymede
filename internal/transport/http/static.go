package http

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/zibbp/ganymede/internal/utils"
)

// staticFileHandler serves files below root without directory listings,
// optional dotfile blocking, or symlink escapes. URL prefix is the mounted
// route prefix. Archive-generated media may legitimately have leading dots
// (for example a title starting with ".NET"), so video roots allow them.
func (h *Handler) staticFileHandler(root, urlPrefix string, allowDotfiles bool) echo.HandlerFunc {
	return func(c echo.Context) error {
		req := c.Request()
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			return echo.NewHTTPError(http.StatusMethodNotAllowed, "method not allowed")
		}
		rel := strings.TrimPrefix(req.URL.Path, urlPrefix)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || strings.HasSuffix(rel, "/") || strings.Contains(rel, "\\") {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		clean := filepath.Clean(filepath.FromSlash(rel))
		if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		if !allowDotfiles {
			for _, component := range strings.Split(clean, string(filepath.Separator)) {
				if strings.HasPrefix(component, ".") {
					return echo.NewHTTPError(http.StatusNotFound, "not found")
				}
			}
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		target := filepath.Join(absRoot, clean)
		if err := utils.ValidatePathWithinRoots(target, absRoot); err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		file, err := os.Open(target)
		if err != nil {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return echo.NewHTTPError(http.StatusNotFound, "not found")
		}
		c.Response().Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Response(), req, info.Name(), modTimeOrZero(info), file)
		return nil
	}
}

// ServeMedia serves configured media files. Videos remain public reads by
// design; temp files are additionally protected by auth middleware in routing.
func (h *Handler) ServeMedia(root, urlPrefix string, allowDotfiles bool) echo.HandlerFunc {
	return h.staticFileHandler(root, urlPrefix, allowDotfiles)
}

func modTimeOrZero(info os.FileInfo) time.Time {
	return info.ModTime()
}
