package channel_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/internal/channel"
	"github.com/zibbp/ganymede/internal/exec"
	"github.com/zibbp/ganymede/internal/platform"
	"github.com/zibbp/ganymede/internal/server"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests"
)

type stubChannelPlatform struct {
	platform.Platform
	getChannel func(ctx context.Context, channelName *string, channelID *string) (*platform.ChannelInfo, error)
}

func (s stubChannelPlatform) GetChannel(ctx context.Context, channelName *string, channelID *string) (*platform.ChannelInfo, error) {
	return s.getChannel(ctx, channelName, channelID)
}

type ChannelTest struct {
	App *server.Application
}

var (
	TestChannelName        = "test_channel"
	TestChannelExtID       = "123456789"
	TestChannelDisplayName = "Test Channel"
	TestChannelImagePath   = "/vods/test_channel/test_channel.jpg"
)

// TestChannel tests the channel service. This function runs all the tests to avoid spinning up multiple containers.
func TestChannel(t *testing.T) {
	app, err := tests.Setup(t)
	assert.NoError(t, err)

	channelTest := ChannelTest{App: app}

	t.Run("TestCreateChannel", channelTest.CreateChannelTest)
	t.Run("TestCreateChannelInvalid", channelTest.CreateChannelInvalidTest)
	t.Run("TestGetChannels", channelTest.GetChannelsTest)
	t.Run("TestGetChannel", channelTest.GetChannelTest)
	t.Run("TestGetChannelByName", channelTest.GetChannelByNameTest)
	t.Run("TestGetChannelByExtId", channelTest.GetChannelByExtIdTest)
	t.Run("TestDeleteChannel", channelTest.DeleteChannelTest)
	t.Run("TestUpdateChannel", channelTest.UpdateChannelTest)
	t.Run("TestCheckChannelExists", channelTest.CheckChannelExistsTest)
	t.Run("TestCheckChannelExistsByExtId", channelTest.CheckChannelExistsByExtIdTest)

}

// CreateChannelTest tests the CreateChannel function
func (s *ChannelTest) CreateChannelTest(t *testing.T) {
	channel, err := s.App.ChannelService.CreateChannel(channel.Channel{
		ExtID:       TestChannelExtID,
		Name:        TestChannelName,
		DisplayName: TestChannelDisplayName,
		ImagePath:   TestChannelImagePath,
	})
	assert.NoError(t, err)
	assert.Equal(t, "123456789", channel.ExtID)
	assert.Equal(t, "test_channel", channel.Name)
	assert.Equal(t, "Test Channel", channel.DisplayName)
	assert.Equal(t, "/vods/test_channel/test_channel.jpg", channel.ImagePath)
}

// CreateChannelInvalid tests the CreateChannel function with invalid data
func (s *ChannelTest) CreateChannelInvalidTest(t *testing.T) {
	_, err := s.App.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "123456789", // duplicate of the previous test
		Name:        "duplicate channel",
		DisplayName: "Duplicate Channel",
		ImagePath:   "/vods/test_channel/duplicate_channel.jpg",
	})
	assert.Error(t, err)
}

// GetChannelsTest tests the GetChannels function
func (s *ChannelTest) GetChannelsTest(t *testing.T) {
	channels, err := s.App.ChannelService.GetChannels()
	assert.NoError(t, err)
	assert.Equal(t, 1, len(channels))
}

// GetChannelTest tests the GetChannel function
func (s *ChannelTest) GetChannelTest(t *testing.T) {
	channel, err := s.App.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "12345",
		Name:        "get_channel_test",
		DisplayName: "Get Channel Test",
		ImagePath:   "/vods/get_channel_test/get_channel_test.jpg",
	})
	assert.NoError(t, err)

	getChannel, err := s.App.ChannelService.GetChannel(channel.ID)
	assert.NoError(t, err)
	assert.Equal(t, channel.ID, getChannel.ID)
	assert.Equal(t, "get_channel_test", getChannel.Name)
	assert.Equal(t, "Get Channel Test", getChannel.DisplayName)
	assert.Equal(t, "/vods/get_channel_test/get_channel_test.jpg", getChannel.ImagePath)
}

// GetChannelByNameTest tests the GetChannelByName function
func (s *ChannelTest) GetChannelByNameTest(t *testing.T) {
	channel, err := s.App.ChannelService.GetChannelByName(TestChannelName)
	assert.NoError(t, err)
	assert.Equal(t, TestChannelName, channel.Name)
	assert.Equal(t, TestChannelExtID, channel.ExtID)
	assert.Equal(t, TestChannelDisplayName, channel.DisplayName)
	assert.Equal(t, TestChannelImagePath, channel.ImagePath)
}

// GetChannelByExtIdTest tests the GetChannelByExtId function
func (s *ChannelTest) GetChannelByExtIdTest(t *testing.T) {
	channel, err := s.App.ChannelService.GetChannelByExtId(TestChannelExtID)
	assert.NoError(t, err)
	assert.Equal(t, TestChannelName, channel.Name)
	assert.Equal(t, TestChannelExtID, channel.ExtID)
	assert.Equal(t, TestChannelDisplayName, channel.DisplayName)
	assert.Equal(t, TestChannelImagePath, channel.ImagePath)
}

// DeleteChannelTest tests the DeleteChannel function
func (s *ChannelTest) DeleteChannelTest(t *testing.T) {
	channel, err := s.App.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "1234",
		Name:        "delete_me",
		DisplayName: "Delete Me",
		ImagePath:   "/vods/delete_me/delete_me.jpg",
	})
	assert.NoError(t, err)

	err = s.App.ChannelService.DeleteChannel(channel.ID)
	assert.NoError(t, err)
	_, err = s.App.ChannelService.GetChannel(channel.ID)
	assert.Error(t, err)
}

// UpdateChannelTest tests the UpdateChannel function
func (s *ChannelTest) UpdateChannelTest(t *testing.T) {
	createdChannel, err := s.App.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "1234",
		Name:        "update_me",
		DisplayName: "Update Me",
		ImagePath:   "/vods/update_me/update_me.jpg",
	})
	assert.NoError(t, err)

	updatedChannel, err := s.App.ChannelService.UpdateChannel(createdChannel.ID, channel.Channel{
		Name:          "updated_channel",
		DisplayName:   "Updated Channel",
		ImagePath:     "/vods/updated_channel/updated_channel.jpg",
		Retention:     true,
		RetentionDays: 30,
	})
	assert.NoError(t, err)
	assert.Equal(t, "updated_channel", updatedChannel.Name)
	assert.Equal(t, "Updated Channel", updatedChannel.DisplayName)
	assert.Equal(t, "/vods/updated_channel/updated_channel.jpg", updatedChannel.ImagePath)
	assert.Equal(t, true, updatedChannel.Retention)
	assert.Equal(t, int64(30), updatedChannel.RetentionDays)
}

// CheckChannelExistsTest tests the CheckChannelExists function
func (s *ChannelTest) CheckChannelExistsTest(t *testing.T) {
	exists := s.App.ChannelService.CheckChannelExists(TestChannelName)
	assert.True(t, exists)

	exists = s.App.ChannelService.CheckChannelExists("non_existent_channel")
	assert.False(t, exists)
}

// CheckChannelExistsByExtIdTest tests the CheckChannelExistsByExtId function
func (s *ChannelTest) CheckChannelExistsByExtIdTest(t *testing.T) {
	exists := s.App.ChannelService.CheckChannelExistsByExtId(TestChannelExtID)
	assert.True(t, exists)

	exists = s.App.ChannelService.CheckChannelExistsByExtId("123")
	assert.False(t, exists)
}

// TestUpdateChannelImageUsesChannelPlatform verifies Kick channels resolve
// their own provider, send ext_login, and write into their collision folder.
func TestUpdateChannelImageUsesChannelPlatform(t *testing.T) {
	app, err := tests.Setup(t)
	require.NoError(t, err)
	ctx := context.Background()

	pngData := []byte("\x89PNG\r\n\x1a\nprofile")
	webpData, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoIAAQAAgA0JaACdLoB+AADsAD+8Oj3/yC5YXXI1/8gP+QH/ID/+PIAAAA=")
	require.NoError(t, err)
	var imageMu sync.RWMutex
	imageData := pngData
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		imageMu.RLock()
		data := imageData
		imageMu.RUnlock()
		_, _ = w.Write(data)
	}))
	defer imageServer.Close()

	var requestedLogin string
	var calls int
	fakeKick := stubChannelPlatform{getChannel: func(ctx context.Context, channelName *string, channelID *string) (*platform.ChannelInfo, error) {
		calls++
		require.NotNil(t, channelName)
		require.Nil(t, channelID)
		requestedLogin = *channelName
		return &platform.ChannelInfo{
			ID:              "kick:123",
			Login:           "remote-slug",
			DisplayName:     "Remote Name",
			ProfileImageURL: imageServer.URL + "/profile",
		}, nil
	}}
	originalRegistry := app.ChannelService.Platforms
	app.ChannelService.Platforms = platform.NewRegistry(map[utils.VideoPlatform]platform.Platform{
		utils.PlatformKick: fakeKick,
	})
	t.Cleanup(func() { app.ChannelService.Platforms = originalRegistry })

	created, err := app.ChannelService.CreateChannel(channel.Channel{
		ExtID:       "kick:123",
		Name:        "collision_kick",
		DisplayName: "Collision (Kick)",
		ImagePath:   "/old/profile.png",
		Platform:    utils.PlatformKick,
		ExtLogin:    "remote-slug",
	})
	require.NoError(t, err)

	basePath := channel.ProfileImageBasePath(created.Name, created.ExtID, created.DisplayName)
	require.NoError(t, os.MkdirAll(filepath.Dir(basePath), 0o755))
	pngPath := basePath + ".png"
	webpPath := basePath + ".webp"
	require.NoError(t, os.RemoveAll(pngPath))
	require.NoError(t, os.RemoveAll(webpPath))

	// PNG source keeps the .png extension.
	require.NoError(t, app.ChannelService.UpdateChannelImage(ctx, created.ID, false))
	require.Equal(t, 1, calls)
	require.Equal(t, "remote-slug", requestedLogin)
	assert.FileExists(t, pngPath)
	data, err := os.ReadFile(pngPath)
	require.NoError(t, err)
	assert.Equal(t, pngData, data)
	updated, err := app.Database.Client.Channel.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, pngPath, updated.ImagePath)

	// Switching to WebP writes .webp, removes .png, and updates the DB path.
	imageMu.Lock()
	imageData = webpData
	imageMu.Unlock()
	require.NoError(t, app.ChannelService.UpdateChannelImage(ctx, created.ID, true))
	require.Equal(t, 2, calls)
	assert.FileExists(t, webpPath)
	assert.NoFileExists(t, pngPath)
	webpFile, err := os.ReadFile(webpPath)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(webpData, webpFile))
	isWebP, err := exec.IsWebPFile(webpPath)
	require.NoError(t, err)
	assert.True(t, isWebP)
	updated, err = app.Database.Client.Channel.Get(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, webpPath, updated.ImagePath)

	// Unchanged WebP image is not rewritten.
	infoBefore, err := os.Stat(webpPath)
	require.NoError(t, err)
	require.NoError(t, app.ChannelService.UpdateChannelImage(ctx, created.ID, true))
	infoAfter, err := os.Stat(webpPath)
	require.NoError(t, err)
	assert.Equal(t, infoBefore.ModTime(), infoAfter.ModTime())
}

// func TestPlatformTwitchChannel(t *testing.T) {
// 	ctx := context.Background()
// 	app, err := tests.Setup(t)
// 	assert.NoError(t, err)

// 	// test ArchiveChannel
// 	chann, err := app.ArchiveService.ArchiveChannel(ctx, "sodapoppin")
// 	assert.NoError(t, err)
// 	assert.Equal(t, "sodapoppin", chann.Name)

// 	if _, err := os.Stat(chann.ImagePath); errors.Is(err, os.ErrNotExist) {
// 		t.Errorf("image not found: %s", chann.ImagePath)
// 	}

// 	// remove image
// 	err = os.Remove(chann.ImagePath)
// 	assert.NoError(t, err)

// 	// test UpdateChannelImage
// 	assert.NoError(t, app.ChannelService.UpdateChannelImage(ctx, chann.ID))

// 	// ensure image exists
// 	if _, err := os.Stat(chann.ImagePath); errors.Is(err, os.ErrNotExist) {
// 		t.Errorf("image not found: %s", chann.ImagePath)
// 	}
// }
