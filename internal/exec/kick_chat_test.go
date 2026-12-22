package exec

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/utils"
)

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 10), G: uint8(y * 20), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func kickSubscriberBadge(months int, src string) platform.KickSubscriberBadge {
	var badge platform.KickSubscriberBadge
	badge.Months = months
	badge.BadgeImage.Src = src
	return badge
}

func TestReplaceKickEmoteTokens(t *testing.T) {
	body, emotes := replaceKickEmoteTokens("hi [emote:37226:KEKW] x [emote:1:a] [emote:37226:KEKW]")
	require.Equal(t, "hi KEKW x a KEKW", body)
	require.Len(t, emotes, 2)
	require.Equal(t, "37226", emotes[0].ID)
	require.Equal(t, []string{"3-6", "12-15"}, emotes[0].Locations)
	require.Equal(t, []string{"10-10"}, emotes[1].Locations)
	for _, e := range emotes {
		for _, loc := range e.Locations {
			var a, b int
			_, err := fmtSscanLoc(loc, &a, &b)
			require.NoError(t, err)
			require.Equal(t, e.Name, body[a:b+1])
		}
	}

	plain, none := replaceKickEmoteTokens("no emotes here")
	require.Equal(t, "no emotes here", plain)
	require.Empty(t, none)
}

func TestReplaceKickEmoteTokensMultibyte(t *testing.T) {
	body, emotes := replaceKickEmoteTokens("🥥 [emote:5:pog]")
	require.Equal(t, "🥥 pog", body)
	require.Equal(t, []string{"5-7"}, emotes[0].Locations)
	require.Equal(t, "pog", body[5:8])
}

const kickSampleMessage = `{"id":"25a07e86-0f34-482d-a83d-03a7d7b3e399","chatroom_id":668,"content":"like brake [emote:5748004:collectiblesGoldenNAHH]","type":"message","created_at":"2026-11-20T03:03:23+00:00","sender":{"id":113930042,"username":"ExodiaKa","slug":"exodiaka","identity":{"color":"#FFAE76","badges":[{"type":"subscriber","text":"Subscriber","count":1}],"badges_v2":[{"name":"Flyby","badge_type":"global","image_url":"https://ext.cdn.kick.com/chat/badges/Flyby.png"}]}}}`

func TestConvertKickChatMessage(t *testing.T) {
	var msg kickChatMessage
	require.NoError(t, json.Unmarshal([]byte(kickSampleMessage), &msg))
	c := convertKickChatMessage(msg, time.Now())

	require.Equal(t, "like brake collectiblesGoldenNAHH", c.Message)
	require.Equal(t, "exodiaka", c.Author.Name)
	require.Equal(t, "ExodiaKa", c.Author.DisplayName)
	require.Equal(t, "113930042", c.Author.ID)
	require.True(t, c.Author.IsSubscriber)
	require.Equal(t, "#FFAE76", c.Colour)
	require.Equal(t, time.Date(2026, 11, 20, 3, 3, 23, 0, time.UTC).UnixMicro(), c.Timestamp)
	// Both the legacy subscriber badge and the V2 badge are retained.
	require.Len(t, c.Author.Badges, 2)
	require.Equal(t, "subscriber", c.Author.Badges[0].Name)
	require.Equal(t, "Subscriber", c.Author.Badges[0].Title)
	require.Equal(t, "1", c.Author.Badges[0].Version)
	require.Empty(t, c.Author.Badges[0].Icons)
	require.Equal(t, "Flyby_"+kickBadgeVersion("https://ext.cdn.kick.com/chat/badges/Flyby.png"), c.Author.Badges[1].Name)
	require.Equal(t, "Flyby", c.Author.Badges[1].Title)
	require.Equal(t, "1", c.Author.Badges[1].Version)
	require.Equal(t, "https://ext.cdn.kick.com/chat/badges/Flyby.png", c.Author.Badges[1].Icons[0].URL)
}

func TestConvertKickChatMessageMergesLegacyAndV2Badges(t *testing.T) {
	raw := `{"id":"m1","chatroom_id":9146,"content":"hello","type":"message","created_at":"2026-12-17T18:33:58+00:00","sender":{"id":22583360,"username":"man1250Lucifer0","slug":"man1250lucifer0","identity":{"color":"#FF2C56","badges":[{"type":"subscriber","text":"Subscriber","count":14},{"type":"sub_gifter","text":"Sub Gifter","count":2}],"badges_v2":[{"name":"level","badge_type":"global","image_url":"https://ext.cdn.kick.com/chat/badges/level.png"}]}}}`
	var msg kickChatMessage
	require.NoError(t, json.Unmarshal([]byte(raw), &msg))
	badges := []platform.KickSubscriberBadge{
		kickSubscriberBadge(1, "https://badges.test/1.png"),
		kickSubscriberBadge(12, "https://badges.test/12.png"),
		kickSubscriberBadge(24, "https://badges.test/24.png"),
	}

	c := convertKickChatMessage(msg, time.Now(), badges...)
	require.True(t, c.Author.IsSubscriber)
	require.Len(t, c.Author.Badges, 3)

	require.Equal(t, "subscriber", c.Author.Badges[0].Name)
	require.Equal(t, "Subscriber", c.Author.Badges[0].Title)
	require.Equal(t, "14", c.Author.Badges[0].Version)
	require.Len(t, c.Author.Badges[0].Icons, 1)
	require.Equal(t, "https://badges.test/12.png", c.Author.Badges[0].Icons[0].URL)

	require.Equal(t, "sub_gifter", c.Author.Badges[1].Name)
	require.Equal(t, "Sub Gifter", c.Author.Badges[1].Title)
	require.Equal(t, "2", c.Author.Badges[1].Version)
	require.Empty(t, c.Author.Badges[1].Icons)

	require.Equal(t, "level_"+kickBadgeVersion("https://ext.cdn.kick.com/chat/badges/level.png"), c.Author.Badges[2].Name)
	require.Equal(t, "level", c.Author.Badges[2].Title)
	require.Equal(t, "https://ext.cdn.kick.com/chat/badges/level.png", c.Author.Badges[2].Icons[0].URL)
}

func TestConvertKickChatMessageReply(t *testing.T) {
	raw := `{"id":"r1","chatroom_id":1,"content":"yes","type":"reply","created_at":"2026-11-20T03:03:23+00:00","sender":{"id":2,"username":"Bob","slug":"bob","identity":{"color":"","badges":[{"type":"moderator","text":"Moderator"}],"badges_v2":[]}},"metadata":{"original_sender":{"id":"7","username":"Alice"},"original_message":{"id":"m0","content":"ok? [emote:9:pog]"}}}`
	var msg kickChatMessage
	require.NoError(t, json.Unmarshal([]byte(raw), &msg))
	c := convertKickChatMessage(msg, time.Now())
	require.True(t, c.Author.IsModerator)
	require.NotNil(t, c.Reply)
	require.Equal(t, "m0", c.Reply.ParentMsgID)
	require.Equal(t, "Alice", c.Reply.ParentDisplayName)
	require.Equal(t, "ok? pog", c.Reply.ParentMsgBody)
	require.Equal(t, "moderator", c.Author.Badges[0].Name)
}

// Kick comments must survive the shared live-chat -> archive converter with
// emote fragments aligned to the message text.
func TestKickChatThroughTDLConverter(t *testing.T) {
	dir := t.TempDir()
	var msg kickChatMessage
	require.NoError(t, json.Unmarshal([]byte(kickSampleMessage), &msg))
	start := time.Date(2026, 11, 20, 3, 0, 0, 0, time.UTC)
	c := convertKickChatMessage(msg, start)

	livePath := filepath.Join(dir, "live.json")
	data, err := json.Marshal([]utils.LiveComment{c})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(livePath, data, 0o644))

	outPath := filepath.Join(dir, "convert.json")
	require.NoError(t, utils.ConvertTwitchLiveChatToTDLChat(livePath, outPath, "xqc", "vid", "123", 668, start, "", 0))

	var converted struct {
		Comments []struct {
			ContentOffsetSeconds float64 `json:"content_offset_seconds"`
			Message              struct {
				Body      string `json:"body"`
				Fragments []struct {
					Text     string `json:"text"`
					Emoticon *struct {
						EmoticonID string `json:"emoticon_id"`
					} `json:"emoticon"`
				} `json:"fragments"`
			} `json:"message"`
		} `json:"comments"`
	}
	out, err := os.ReadFile(outPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(out, &converted))
	// The converter prepends a synthetic "Initial chat message" comment.
	require.Len(t, converted.Comments, 2)
	cm := converted.Comments[1]
	require.Equal(t, "like brake collectiblesGoldenNAHH", cm.Message.Body)
	require.InDelta(t, 203, cm.ContentOffsetSeconds, 1)
	var emoteFrag bool
	for _, f := range cm.Message.Fragments {
		if f.Emoticon != nil && f.Emoticon.EmoticonID == "5748004" {
			require.Equal(t, "collectiblesGoldenNAHH", f.Text)
			emoteFrag = true
		}
	}
	require.True(t, emoteFrag, "expected an emote fragment")
}

func fmtSscanLoc(loc string, a, b *int) (int, error) {
	return fmt.Sscanf(loc, "%d-%d", a, b)
}

func TestFetchKickAssets(t *testing.T) {
	t.Parallel()
	pngData := testPNG(t, 8, 4)
	var flaky atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write(pngData)
		case "/huge":
			_, _ = w.Write(make([]byte, kickAssetMaxBytes+1))
		case "/html":
			_, _ = w.Write([]byte("<html>error</html>"))
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/flaky":
			if flaky.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write(pngData)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	assets, err := fetchKickAssets(context.Background(), []string{srv.URL + "/ok", srv.URL + "/gone", srv.URL + "/huge", srv.URL + "/html", srv.URL + "/flaky"})
	require.NoError(t, err)
	require.Contains(t, assets, srv.URL+"/ok")
	require.Contains(t, assets, srv.URL+"/flaky", "transient failure should be retried")
	assert.NotContains(t, assets, srv.URL+"/gone")
	assert.NotContains(t, assets, srv.URL+"/huge")
	assert.NotContains(t, assets, srv.URL+"/html")

	decoded, err := base64.StdEncoding.DecodeString(assets[srv.URL+"/ok"].data)
	require.NoError(t, err)
	require.True(t, bytes.Equal(pngData, decoded), "PNG asset bytes should be preserved")
	cfg, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	require.NoError(t, err)
	require.Equal(t, "png", format)
	require.Equal(t, 8, cfg.Width)
	require.Equal(t, 4, cfg.Height)
	require.Equal(t, int64(56), assets[srv.URL+"/ok"].width)
	require.Equal(t, int64(28), assets[srv.URL+"/ok"].height)

	_, err = fetchKickAssets(context.Background(), []string{srv.URL + "/ok", srv.URL + "/down"})
	assert.Error(t, err, "persistent transient failure must fail the embed")
}

func TestFetchKickAssetPreservesWebP(t *testing.T) {
	t.Parallel()
	webpData, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoIAAQAAgA0JaACdLoB+AADsAD+8Oj3/yC5YXXI1/8gP+QH/ID/+PIAAAA=")
	require.NoError(t, err)
	require.True(t, isWebP(webpData))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(webpData)
	}))
	defer srv.Close()

	assets, err := fetchKickAssets(context.Background(), []string{srv.URL + "/emote.webp"})
	require.NoError(t, err)
	asset, ok := assets[srv.URL+"/emote.webp"]
	require.True(t, ok)
	decoded, err := base64.StdEncoding.DecodeString(asset.data)
	require.NoError(t, err)
	require.True(t, bytes.Equal(webpData, decoded), "WebP asset bytes should be preserved")
	require.True(t, isWebP(decoded))
	cfg, format, err := image.DecodeConfig(bytes.NewReader(decoded))
	require.NoError(t, err)
	require.Equal(t, "webp", format)
	require.Equal(t, 8, cfg.Width)
	require.Equal(t, 4, cfg.Height)
	require.Equal(t, int64(56), asset.width)
	require.Equal(t, int64(28), asset.height)
}

func TestEmbedKickChatAssetsFetchesOnlyUsedBadges(t *testing.T) {
	t.Parallel()
	webpData, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoIAAQAAgA0JaACdLoB+AADsAD+8Oj3/yC5YXXI1/8gP+QH/ID/+PIAAAA=")
	require.NoError(t, err)
	var unusedRequests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unused" {
			unusedRequests.Add(1)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(webpData)
	}))
	defer srv.Close()

	dir := t.TempDir()
	livePath, tdlPath, outPath := filepath.Join(dir, "live.json"), filepath.Join(dir, "tdl.json"), filepath.Join(dir, "out.json")
	badge := func(name string) utils.LiveCommentBadge {
		return utils.LiveCommentBadge{Name: name, Version: "1", Icons: []utils.LiveCommentBadgeIcon{{URL: srv.URL + "/" + name}}}
	}
	comments := make([]utils.LiveComment, 2)
	comments[0].Author.Badges = []utils.LiveCommentBadge{badge("used")}
	comments[1].Author.Badges = []utils.LiveCommentBadge{badge("unused")}
	live, err := json.Marshal(comments)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(livePath, live, 0o600))
	require.NoError(t, os.WriteFile(tdlPath, []byte(`{"comments":[{"message":{"user_badges":[{"_id":"used","version":"1"}]}}]}`), 0o600))

	require.NoError(t, EmbedKickChatAssets(context.Background(), livePath, tdlPath, outPath))
	out, err := os.ReadFile(outPath)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"name":"used"`)
	assert.Zero(t, unusedRequests.Load())

	var embedded struct {
		EmbeddedData struct {
			TwitchBadges []struct {
				Name     string `json:"name"`
				Versions map[string]struct {
					Bytes string `json:"bytes"`
				} `json:"versions"`
			} `json:"twitchBadges"`
		} `json:"embeddedData"`
	}
	require.NoError(t, json.Unmarshal(out, &embedded))
	foundUsed := false
	for _, badge := range embedded.EmbeddedData.TwitchBadges {
		if badge.Name != "used" {
			continue
		}
		foundUsed = true
		for version, data := range badge.Versions {
			raw, err := base64.StdEncoding.DecodeString(data.Bytes)
			require.NoError(t, err)
			require.Truef(t, isWebP(raw), "badge %s/%s should retain WebP bytes", badge.Name, version)
		}
	}
	require.True(t, foundUsed)
}

func TestKickPusherFrameDataForms(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`{"event":"e","data":"{\"id\":\"1\"}"}`: `{"id":"1"}`,
		`{"event":"e","data":{"code":4009}}`:    `{"code":4009}`,
		`{"event":"e"}`:                         "",
	} {
		var frame kickPusherFrame
		require.NoError(t, json.Unmarshal([]byte(raw), &frame))
		assert.Equal(t, want, string(frame.Data))
	}
}
