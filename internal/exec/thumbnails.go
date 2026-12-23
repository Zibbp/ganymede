package exec

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/rs/zerolog/log"
)

type GenerateThumbnailsInput struct {
	Video        string
	Duration     int
	Interval     int
	ThumbnailDir string
	Width        int
	Height       int
}

type CreateSpritesInput struct {
	SpriteDir    string
	ThumbnailDir string
	Width        int
	Height       int
	TilesX       int
	TilesY       int
}

// GenerateThumbnails extracts frames from the video at specified intervals.
func GenerateThumbnails(ctx context.Context, config GenerateThumbnailsInput) error {
	if config.Duration <= 0 {
		return fmt.Errorf("video duration must be greater than zero")
	}
	if config.Interval <= 0 {
		return fmt.Errorf("thumbnail interval must be greater than zero")
	}

	// Extract frames at intervals
	format := fmt.Sprintf("frame%%0%dd.jpg", 8)
	generatedThumbnails := 0
	consecutiveMissingThumbnails := 0
	for t := 0; t < config.Duration; t += config.Interval {
		if err := ctx.Err(); err != nil {
			return err
		}
		outputPath := filepath.Join(config.ThumbnailDir, fmt.Sprintf(format, t))

		// Try fast method: seek to time and select I-frame
		argsSelect := []string{
			"-hide_banner", "-an",
			"-protocol_whitelist", "file,pipe",
			"-ss", strconv.Itoa(t),
			"-i", config.Video,
			"-frames:v", "1",
			"-q:v", "10",
			"-err_detect", "ignore_err",
			"-vf", fmt.Sprintf(
				"select='eq(pict_type\\,I)',scale=%d:%d",
				config.Width, config.Height),
			"-y",
			outputPath,
		}

		cmd := exec.CommandContext(ctx, "ffmpeg", argsSelect...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			// verify file exists and is non-zero
			if fi, statErr := os.Stat(outputPath); statErr == nil && fi.Size() > 0 {
				generatedThumbnails++
				consecutiveMissingThumbnails = 0
				continue // success
			}
		}

		log.Info().Msgf("I-frame select thumbnail failed for t=%d, trying fallback method", t)

		// Fallback method
		argsFallback := []string{
			"-hide_banner", "-an",
			"-protocol_whitelist", "file,pipe",
			"-ss", strconv.Itoa(t),
			"-i", config.Video,
			"-vframes", "1",
			"-q:v", "10",
			"-vf", fmt.Sprintf("scale=%d:%d", config.Width, config.Height),
			"-y",
			outputPath,
		}

		cmd2 := exec.CommandContext(ctx, "ffmpeg", argsFallback...)
		out2, err2 := cmd2.CombinedOutput()
		if err2 != nil {
			// both attempts failed
			log.Printf("thumbnail failed for t=%d: firstErr=%v firstOut=%s\nsecondErr=%v secondOut=%s",
				t, err, string(out), err2, string(out2))
			consecutiveMissingThumbnails++
			if generatedThumbnails > 0 && consecutiveMissingThumbnails >= 2 {
				log.Warn().Int("time", t).Msg("stopping sprite extraction after consecutive out-of-range thumbnails")
				break
			}
			continue
		}

		// verify file exists and is non-zero
		if fi, statErr := os.Stat(outputPath); statErr != nil || fi.Size() == 0 {
			log.Printf("thumbnail generated but file missing or zero-sized for t=%d (path=%s)", t, outputPath)
			consecutiveMissingThumbnails++
			if generatedThumbnails > 0 && consecutiveMissingThumbnails >= 2 {
				log.Warn().Int("time", t).Msg("stopping sprite extraction after consecutive out-of-range thumbnails")
				break
			}
			continue
		}
		generatedThumbnails++
		consecutiveMissingThumbnails = 0

	}
	if generatedThumbnails == 0 {
		return fmt.Errorf("no thumbnails could be extracted from %s", config.Video)
	}
	return nil
}

// CreateSprites generates multiple sprite images, each containing a maximum of tilesX * tilesY thumbnails.
func CreateSprites(config CreateSpritesInput) ([]string, error) {
	// Read thumbnail files
	thumbFiles, err := filepath.Glob(filepath.Join(config.ThumbnailDir, "frame*.jpg"))
	if err != nil {
		return nil, fmt.Errorf("failed to read thumbnails: %w", err)
	}

	if len(thumbFiles) == 0 {
		return nil, fmt.Errorf("no thumbnails found in %s", config.ThumbnailDir)
	}

	// Calculate max thumbnails per sprite
	maxThumbnails := config.TilesX * config.TilesY
	spriteIndex := 0

	var spritePaths []string

	for i := 0; i < len(thumbFiles); i += maxThumbnails {
		end := i + maxThumbnails
		if end > len(thumbFiles) {
			end = len(thumbFiles)
		}

		// Create a sprite for the current batch
		spriteWidth := config.Width * config.TilesX
		spriteHeight := config.Height * config.TilesY
		sprite := image.NewRGBA(image.Rect(0, 0, spriteWidth, spriteHeight))

		for j, thumbPath := range thumbFiles[i:end] {
			// Open thumbnail
			file, err := os.Open(thumbPath)
			if err != nil {
				return nil, fmt.Errorf("failed to open thumbnail %s: %w", thumbPath, err)
			}
			defer func() {
				if err := file.Close(); err != nil {
					log.Debug().Err(err).Msg("failed to close thumbnail file")
				}
			}()

			img, _, err := image.Decode(file)
			if err != nil {
				return nil, fmt.Errorf("failed to decode thumbnail %s: %w", thumbPath, err)
			}

			// Calculate position in sprite
			x := (j % config.TilesX) * config.Width
			y := (j / config.TilesX) * config.Height
			rect := image.Rect(x, y, x+config.Width, y+config.Height)
			draw.Draw(sprite, rect, img, image.Point{}, draw.Src)
		}

		// Save the sprite image
		spritePath := filepath.Join(config.SpriteDir, fmt.Sprintf("sprite-%03d.jpg", spriteIndex))
		spriteFile, err := os.Create(spritePath)
		if err != nil {
			return nil, fmt.Errorf("failed to create sprite file %s: %w", spritePath, err)
		}
		defer func() {
			if err := spriteFile.Close(); err != nil {
				log.Debug().Err(err).Msg("failed to close sprite file")
			}
		}()

		if err := jpeg.Encode(spriteFile, sprite, &jpeg.Options{Quality: 90}); err != nil {
			return nil, fmt.Errorf("failed to save sprite image %s: %w", spritePath, err)
		}

		spritePaths = append(spritePaths, spritePath)

		spriteIndex++
	}

	return spritePaths, nil
}
