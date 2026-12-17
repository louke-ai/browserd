package session

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"strings"
	"time"

	"browserd/internal/cdp"
)

// ApplyDialogPolicy configures how future native JS dialogs (alert/confirm/prompt/beforeunload) are handled.
func (s *Session) ApplyDialogPolicy(policy DialogPolicy) {
	mode := strings.ToLower(strings.TrimSpace(policy.Mode))
	if mode != "accept" && mode != "dismiss" {
		mode = "dismiss"
	}
	s.dialogMu.Lock()
	s.dialogPolicy = DialogPolicy{
		Mode:              mode,
		PromptText:        policy.PromptText,
		BlockBeforeUnload: policy.BlockBeforeUnload,
	}
	s.dialogMu.Unlock()
}

func (s *Session) currentDialogPolicy() DialogPolicy {
	s.dialogMu.RLock()
	defer s.dialogMu.RUnlock()
	if s.dialogPolicy.Mode == "" {
		return DialogPolicy{Mode: "dismiss"}
	}
	return s.dialogPolicy
}

// attachDialogHandler enables Page events (never Runtime.enable) and handles JS dialogs asynchronously
// so native alert()/confirm()/prompt() never deadlock CDP calls.
func (s *Session) attachDialogHandler(entry *tabEntry) {
	if entry == nil || entry.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = entry.client.Call(ctx, "Page.enable", nil, nil)
	cancel()

	ch, unsub := entry.client.Subscribe("Page.javascriptDialogOpening")
	entry.unsubDialog = unsub

	go func(client *cdp.Client, events <-chan json.RawMessage) {
		for {
			select {
			case <-client.Done():
				return
			case raw, ok := <-events:
				if !ok {
					return
				}
				var evt struct {
					Type          string `json:"type"`
					Message       string `json:"message"`
					DefaultPrompt string `json:"defaultPrompt"`
				}
				_ = json.Unmarshal(raw, &evt)
				policy := s.currentDialogPolicy()
				accept := shouldAcceptDialog(evt.Type, policy)
				params := map[string]any{
					"accept": accept,
				}
				if evt.Type == "prompt" && accept {
					if policy.PromptText != "" {
						params["promptText"] = policy.PromptText
					} else {
						params["promptText"] = evt.DefaultPrompt
					}
				}
				hCtx, hCancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = client.Call(hCtx, "Page.handleJavaScriptDialog", params, nil)
				hCancel()
			}
		}
	}(entry.client, ch)
}

// shouldAcceptDialog decides whether to accept or dismiss a native JS dialog.
// For "beforeunload", Chromium treats accept=true as "leave/close page" and accept=false as
// "stay on page" (blocking tab closure). Therefore beforeunload defaults to accept=true unless
// explicitly blocked via BlockBeforeUnload.
func shouldAcceptDialog(dialogType string, policy DialogPolicy) bool {
	if strings.EqualFold(strings.TrimSpace(dialogType), "beforeunload") {
		return !policy.BlockBeforeUnload
	}
	return strings.EqualFold(strings.TrimSpace(policy.Mode), "accept")
}

const (
	maxFullPageScreenshotWidth   = 1280
	maxFullPageScreenshotHeight  = 2400
	fullPageScreenshotJPEGQuality = 68
)

// CaptureScreenshotWithOptions captures a JPEG screenshot (optionally full-page).
// Full-page captures are proportionally downscaled to stay within maxFullPageScreenshotWidth x maxFullPageScreenshotHeight.
func (s *Session) CaptureScreenshotWithOptions(ctx context.Context, fullPage bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var res struct {
		Data string `json:"data"`
	}
	params := map[string]any{
		"format":  "jpeg",
		"quality": 75,
	}
	if fullPage {
		params["captureBeyondViewport"] = true
	}
	if err := s.CDPClient.Call(ctx, "Page.captureScreenshot", params, &res); err != nil {
		return "", fmt.Errorf("capture screenshot: %w", err)
	}
	if fullPage && res.Data != "" {
		return boundFullPageJPEG(res.Data, maxFullPageScreenshotWidth, maxFullPageScreenshotHeight, fullPageScreenshotJPEGQuality), nil
	}
	return res.Data, nil
}

// boundFullPageJPEG proportionally downscales an oversized base64-encoded JPEG so it fits within
// maxW x maxH, reducing multimodal vision token bloat on tall pages while keeping UI labels legible.
func boundFullPageJPEG(encoded string, maxW, maxH, quality int) string {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return encoded
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return encoded
	}
	if cfg.Width <= maxW && cfg.Height <= maxH {
		return encoded
	}
	src, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return encoded
	}
	scaleW := float64(maxW) / float64(cfg.Width)
	scaleH := float64(maxH) / float64(cfg.Height)
	scale := math.Min(scaleW, scaleH)
	dstW := int(math.Round(float64(cfg.Width) * scale))
	dstH := int(math.Round(float64(cfg.Height) * scale))
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}
	dst := resizeImageNearest(src, dstW, dstH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
		return encoded
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func resizeImageNearest(src image.Image, dstW, dstH int) *image.RGBA {
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := bounds.Min.Y + (y*srcH)/dstH
		for x := 0; x < dstW; x++ {
			sx := bounds.Min.X + (x*srcW)/dstW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}
