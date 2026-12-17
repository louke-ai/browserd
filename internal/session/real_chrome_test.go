package session

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRealChromeEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	chromeBin, err := FindBrowserExecutable()
	if err != nil {
		t.Skipf("skipping real Chrome test: %v", err)
	}
	t.Logf("Using real Chrome binary: %s", chromeBin)

	tmpProfile := filepath.Join(os.TempDir(), "louke_chrome_real_profile")
	_ = os.RemoveAll(tmpProfile)
	defer os.RemoveAll(tmpProfile)

	pool := NewSessionPool(tmpProfile, true) // Headless mode for automated testing
	defer pool.Close()

	sess, err := pool.GetOrCreateSession(ctx, "test-task-real")
	if err != nil {
		if strings.Contains(err.Error(), "forbidden by its access permissions") {
			t.Skipf("skipping real Chrome test: loopback network access forbidden in sandbox: %v", err)
		}
		t.Fatalf("failed to create real Chrome session: %v", err)
	}
	t.Log("Successfully connected to real Chrome")

	// 1. Navigate to a test form with heading, textbox, and button
	testPageHTML := `data:text/html,<html><head><title>Louke Real Chrome Test</title></head><body style='padding:40px;font-family:sans-serif;'><h1>Louke Automated Test Page</h1><p>Human-like browser kinematics verification.</p><form><input id='title-input' placeholder='Enter article title' style='width:300px;height:30px;font-size:16px;' /><br/><br/><button id='submit-btn' type='button' style='width:120px;height:36px;font-size:16px;'>Publish Now</button></form></body></html>`
	if err := sess.NavigateDefault(ctx, testPageHTML); err != nil {
		t.Fatalf("navigation failed: %v", err)
	}
	t.Log("Successfully navigated to real test page")

	// 2. Prune real Chrome Accessibility Tree
	pruned, err := sess.PrunePage(ctx)
	if err != nil {
		t.Fatalf("prune page failed: %v", err)
	}
	t.Logf("Pruned %d interactive elements, estimated tokens: %d", len(pruned.Nodes), pruned.EstimatedTokens)
	t.Logf("Pruned Text:\n%s", pruned.FormattedText)

	if len(pruned.Nodes) < 2 {
		t.Fatalf("expected at least 2 interactive elements (textbox + button), got %d", len(pruned.Nodes))
	}

	// Find textbox and button refs
	var textboxRef, buttonRef int
	for _, n := range pruned.Nodes {
		if n.Role == "textbox" || strings.Contains(n.Name, "title") {
			textboxRef = n.RefIndex
		}
		if n.Role == "button" || strings.Contains(n.Name, "Publish") {
			buttonRef = n.RefIndex
		}
	}

	if textboxRef == 0 || buttonRef == 0 {
		t.Fatalf("could not identify textbox (ref=%d) or button (ref=%d)", textboxRef, buttonRef)
	}

	// 3. Human click textbox
	t.Logf("Performing human-like click on textbox [ref: %d]...", textboxRef)
	if err := sess.HumanClickRef(ctx, textboxRef); err != nil {
		t.Fatalf("human click textbox failed: %v", err)
	}

	// 4. Biological typing into textbox
	t.Log("Performing biological keyboard typing...")
	if err := sess.HumanType(ctx, "Louke Next-Gen Autonomous AI", true); err != nil {
		t.Fatalf("human type failed: %v", err)
	}

	// 5. Human click button
	t.Logf("Performing human-like click on submit button [ref: %d]...", buttonRef)
	if err := sess.HumanClickRef(ctx, buttonRef); err != nil {
		t.Fatalf("human click button failed: %v", err)
	}

	// 6. Capture real screenshot
	t.Log("Capturing real viewport screenshot...")
	b64Screenshot, err := sess.CaptureScreenshot(ctx)
	if err != nil {
		t.Fatalf("capture screenshot failed: %v", err)
	}
	imgBytes, err := base64.StdEncoding.DecodeString(b64Screenshot)
	if err != nil || len(imgBytes) < 100 {
		t.Fatalf("invalid screenshot bytes: %v, len: %d", err, len(imgBytes))
	}
	// Verify JPEG magic bytes [0xFF, 0xD8, 0xFF] (CaptureScreenshot returns format="jpeg").
	if imgBytes[0] != 0xFF || imgBytes[1] != 0xD8 || imgBytes[2] != 0xFF {
		t.Fatalf("screenshot is not valid JPEG format (magic=%x %x %x)", imgBytes[0], imgBytes[1], imgBytes[2])
	}

	screenshotPath := filepath.Join("..", "..", "bin", "real_chrome_test_screenshot.jpg")
	if err := os.WriteFile(screenshotPath, imgBytes, 0644); err == nil {
		t.Logf("Saved screenshot to %s (%d bytes)", screenshotPath, len(imgBytes))
	}

	// 7. Test CAPTCHA detector on clean page
	isCaptcha, _ := sess.DetectCaptcha(ctx)
	if isCaptcha {
		t.Fatalf("unexpected CAPTCHA false positive on test page")
	}

	t.Log("Real Chrome end-to-end test completed successfully with 100% PASS!")
}
