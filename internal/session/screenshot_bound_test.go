package session

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func encodeTestJPEG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestBoundFullPageJPEGDownscalesOversizedImage(t *testing.T) {
	big := encodeTestJPEG(t, 1920, 4800)
	got := boundFullPageJPEG(big, maxFullPageScreenshotWidth, maxFullPageScreenshotHeight, fullPageScreenshotJPEGQuality)

	raw, err := base64.StdEncoding.DecodeString(got)
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.Width > maxFullPageScreenshotWidth || cfg.Height > maxFullPageScreenshotHeight {
		t.Fatalf("expected dimensions <= %dx%d, got %dx%d", maxFullPageScreenshotWidth, maxFullPageScreenshotHeight, cfg.Width, cfg.Height)
	}
	if cfg.Width != 960 || cfg.Height != 2400 {
		t.Fatalf("expected proportional 960x2400, got %dx%d", cfg.Width, cfg.Height)
	}
}

func TestBoundFullPageJPEGKeepsSmallImageUnchanged(t *testing.T) {
	small := encodeTestJPEG(t, 800, 600)
	got := boundFullPageJPEG(small, maxFullPageScreenshotWidth, maxFullPageScreenshotHeight, fullPageScreenshotJPEGQuality)
	if got != small {
		t.Fatalf("expected image within bounds to remain unchanged")
	}
}
