package tasks

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
)

type failingThumbnailProvider struct {
	platform.Platform
	err error
}

func (p failingThumbnailProvider) GetLiveStream(ctx context.Context, slug string) (*platform.LiveStreamInfo, error) {
	return nil, p.err
}

func TestKickThumbnailLookupFailure(t *testing.T) {
	provider := failingThumbnailProvider{err: errors.New("upstream unavailable")}
	ch := &ent.Channel{Platform: utils.PlatformKick}
	url, err := liveThumbnailURL(t.Context(), provider, ch)
	require.NoError(t, err)
	require.Empty(t, url)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = liveThumbnailURL(ctx, provider, ch)
	require.ErrorIs(t, err, context.Canceled)
	ch.Platform = utils.PlatformTwitch
	_, err = liveThumbnailURL(t.Context(), provider, ch)
	require.ErrorIs(t, err, provider.err)
}
