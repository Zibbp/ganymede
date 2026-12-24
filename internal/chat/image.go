package chat

import "strings"

// ImageDataURL builds a data URL with the MIME type matching the base64
// image payload. Existing data URLs are returned unchanged.
func ImageDataURL(encoded string) string {
	if strings.HasPrefix(encoded, "data:") {
		return encoded
	}
	switch {
	case strings.HasPrefix(encoded, "UklGR"):
		return "data:image/webp;base64," + encoded
	case strings.HasPrefix(encoded, "/9j/"):
		return "data:image/jpeg;base64," + encoded
	case strings.HasPrefix(encoded, "R0lGOD"):
		return "data:image/gif;base64," + encoded
	default:
		return "data:image/png;base64," + encoded
	}
}
