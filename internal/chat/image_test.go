package chat

import "testing"

func TestImageDataURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		encoded string
		want    string
	}{
		{"png", "iVBORw0KGgo", "data:image/png;base64,iVBORw0KGgo"},
		{"webp", "UklGRjwAAABXRUJQ", "data:image/webp;base64,UklGRjwAAABXRUJQ"},
		{"jpeg", "/9j/4AAQ", "data:image/jpeg;base64,/9j/4AAQ"},
		{"gif", "R0lGODlhAQAB", "data:image/gif;base64,R0lGODlhAQAB"},
		{"unknown defaults to png", "AAAA", "data:image/png;base64,AAAA"},
		{"existing data url", "data:image/webp;base64,UklGRg==", "data:image/webp;base64,UklGRg=="},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ImageDataURL(tc.encoded); got != tc.want {
				t.Fatalf("ImageDataURL(%q) = %q, want %q", tc.encoded, got, tc.want)
			}
		})
	}
}
