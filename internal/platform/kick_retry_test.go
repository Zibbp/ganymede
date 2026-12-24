package platform

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func kickResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    request,
	}
}

func liveKickChannelJSON(playbackURL string) string {
	return `{"id":123,"slug":"test","playback_url":"` + playbackURL + `","livestream":{"id":456,"is_live":true}}`
}

const kickTestMasterPlaylist = `#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=6000000,CODECS="avc1.64002a,mp4a.40.2",RESOLUTION=1920x1080,FRAME-RATE=60.000,VIDEO="chunked",AUDIO="audio"
https://example.com/chunked.m3u8
`

func TestKickGetLiveMasterPlaylistRetriesTransientStatuses(t *testing.T) {
	t.Parallel()
	var playbackCalls int
	k := NewKickConnection()
	k.retryBackoff = time.Millisecond
	k.HTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://kick.com/api/v2/channels/test":
			return kickResponse(request, http.StatusOK, liveKickChannelJSON("https://playback.test/master.m3u8")), nil
		case "https://playback.test/master.m3u8":
			playbackCalls++
			switch playbackCalls {
			case 1:
				return kickResponse(request, http.StatusInternalServerError, ""), nil
			case 2:
				return kickResponse(request, http.StatusTooManyRequests, ""), nil
			default:
				return kickResponse(request, http.StatusOK, kickTestMasterPlaylist), nil
			}
		default:
			t.Fatalf("unexpected request: %s", request.URL.String())
			return nil, nil
		}
	})}

	playlist, err := k.GetLiveMasterPlaylist(context.Background(), "test")
	require.NoError(t, err)
	require.Len(t, playlist.Variants, 1)
	require.Equal(t, "chunked", playlist.Variants[0].Video)
	require.Equal(t, 3, playbackCalls)
}

func TestKickGetLiveMasterPlaylistDoesNotRetryNotFound(t *testing.T) {
	t.Parallel()
	var playbackCalls int
	k := NewKickConnection()
	k.retryBackoff = time.Millisecond
	k.HTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://kick.com/api/v2/channels/test":
			return kickResponse(request, http.StatusOK, liveKickChannelJSON("https://playback.test/master.m3u8")), nil
		case "https://playback.test/master.m3u8":
			playbackCalls++
			return kickResponse(request, http.StatusNotFound, ""), nil
		default:
			t.Fatalf("unexpected request: %s", request.URL.String())
			return nil, nil
		}
	})}

	_, err := k.GetLiveMasterPlaylist(context.Background(), "test")
	require.ErrorIs(t, err, errKickPlaylistNotFound)
	require.Equal(t, 1, playbackCalls)
}

func TestKickGetLiveMasterPlaylistRetriesForbiddenUntilExhausted(t *testing.T) {
	t.Parallel()
	var playbackCalls int
	k := NewKickConnection()
	k.retryBackoff = time.Millisecond
	k.HTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://kick.com/api/v2/channels/test":
			return kickResponse(request, http.StatusOK, liveKickChannelJSON("https://playback.test/master.m3u8")), nil
		case "https://playback.test/master.m3u8":
			playbackCalls++
			return kickResponse(request, http.StatusForbidden, ""), nil
		default:
			t.Fatalf("unexpected request: %s", request.URL.String())
			return nil, nil
		}
	})}

	_, err := k.GetLiveMasterPlaylist(context.Background(), "test")
	require.Error(t, err)
	require.Contains(t, err.Error(), "returned 403")
	require.Equal(t, kickMaxAttempts, playbackCalls)
}

func TestKickDoRequestStopsOnContextCancelDuringBackoff(t *testing.T) {
	t.Parallel()
	var playbackCalls int
	k := NewKickConnection()
	k.retryBackoff = time.Hour
	k.HTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch request.URL.String() {
		case "https://kick.com/api/v2/channels/test":
			return kickResponse(request, http.StatusOK, liveKickChannelJSON("https://playback.test/master.m3u8")), nil
		case "https://playback.test/master.m3u8":
			playbackCalls++
			return kickResponse(request, http.StatusServiceUnavailable, ""), nil
		default:
			t.Fatalf("unexpected request: %s", request.URL.String())
			return nil, nil
		}
	})}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := k.GetLiveMasterPlaylist(ctx, "test")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
	require.Equal(t, 1, playbackCalls)
}

func TestKickDoJSONDoesNotRetryNotFound(t *testing.T) {
	t.Parallel()
	var calls int
	k := NewKickConnection()
	k.retryBackoff = time.Millisecond
	k.HTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		return kickResponse(request, http.StatusNotFound, ""), nil
	})}

	_, err := k.GetKickChannel(context.Background(), "missing")
	require.ErrorIs(t, err, errKickNotFound)
	require.Equal(t, 1, calls)
}
