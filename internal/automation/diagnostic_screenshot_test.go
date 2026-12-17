package automation

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"strings"
	"testing"
)

func TestFailureDiagnosticsCompressScreenshotWithinResponseBudget(t *testing.T) {
	driver := newMockDriver()
	driver.url = "https://zhuanlan.zhihu.com/write"
	driver.screenshotValue = noisyPNGBase64(t, 1400, 1100)
	if len(driver.screenshotValue) <= maxDiagnosticScreenshotBase64Bytes {
		t.Fatalf("test screenshot is too small to exercise compression: %d bytes", len(driver.screenshotValue))
	}

	rt := &Runtime{Driver: driver}
	diagnostics := rt.captureDiagnostics(context.Background(), true)
	if diagnostics.ScreenshotBase64 == "" {
		t.Fatalf("expected a compressed diagnostic screenshot, omitted: %s", diagnostics.ScreenshotOmittedReason)
	}
	if diagnostics.ScreenshotMIMEType != "image/jpeg" {
		t.Fatalf("screenshot mime type = %q, want image/jpeg", diagnostics.ScreenshotMIMEType)
	}
	if len(diagnostics.ScreenshotBase64) > maxDiagnosticScreenshotBase64Bytes {
		t.Fatalf("compressed screenshot exceeds budget: %d bytes", len(diagnostics.ScreenshotBase64))
	}
	jpegBytes, err := base64.StdEncoding.DecodeString(diagnostics.ScreenshotBase64)
	if err != nil {
		t.Fatalf("decode compressed screenshot: %v", err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(jpegBytes)); err != nil {
		t.Fatalf("compressed screenshot is not a valid JPEG: %v", err)
	}

	result, err := json.Marshal(RunResult{
		Status: StatusFailed, Error: `step "import" failed`,
		Diagnostics: diagnostics,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The HTTP endpoint repeats diagnostics once at the top level in addition to
	// run_result. Leave enough headroom for that envelope and the execution trace.
	if 2*len(result) >= 4*1024*1024 {
		t.Fatalf("duplicated diagnostics envelope would exceed 4 MiB: %d bytes", 2*len(result))
	}
	if !bytes.Contains(result, []byte(`"error":"step \"import\" failed"`)) ||
		!bytes.Contains(result, []byte(`"current_url":"https://zhuanlan.zhihu.com/write"`)) {
		t.Fatalf("failure context was lost from result: %s", result[:min(len(result), 512)])
	}
}

func TestFailureDiagnosticsOmitUncompressibleOversizedScreenshot(t *testing.T) {
	driver := newMockDriver()
	driver.screenshotValue = strings.Repeat("!", maxDiagnosticScreenshotBase64Bytes+1)
	diagnostics := (&Runtime{Driver: driver}).captureDiagnostics(context.Background(), true)
	if diagnostics.ScreenshotBase64 != "" || diagnostics.ScreenshotMIMEType != "" {
		t.Fatalf("oversized screenshot should be omitted: %+v", diagnostics)
	}
	if diagnostics.ScreenshotOmittedReason == "" {
		t.Fatalf("expected an omission reason: %+v", diagnostics)
	}
	result, err := json.Marshal(RunResult{Status: StatusFailed, Error: "editor import failed", Diagnostics: diagnostics})
	if err != nil {
		t.Fatal(err)
	}
	if len(result) >= 4*1024*1024 || !bytes.Contains(result, []byte(`"error":"editor import failed"`)) ||
		!bytes.Contains(result, []byte(`"ax_tree_snippet":"[1] \u003cbutton\u003e \"Sign In\""`)) {
		t.Fatalf("omitting screenshot must preserve error and AX diagnostics: %s", result)
	}
}

func TestSmallDiagnosticScreenshotRemainsPNG(t *testing.T) {
	driver := newMockDriver()
	driver.screenshotValue = onePixelPNGBase64(t)
	diagnostics := (&Runtime{Driver: driver}).captureDiagnostics(context.Background(), true)
	if diagnostics.ScreenshotBase64 != driver.screenshotValue || diagnostics.ScreenshotMIMEType != "image/png" || diagnostics.ScreenshotOmittedReason != "" {
		t.Fatalf("small PNG screenshot changed unexpectedly: %+v", diagnostics)
	}
}

func onePixelPNGBase64(t *testing.T) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func noisyPNGBase64(t *testing.T, width, height int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = byte(rng.Intn(256))
		img.Pix[i+1] = byte(rng.Intn(256))
		img.Pix[i+2] = byte(rng.Intn(256))
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}
