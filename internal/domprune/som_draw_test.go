package domprune

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

func TestDrawMarksOnJPEG_RendersBoxesAndPreservesDimensions(t *testing.T) {
	// Create a plain white 800x600 JPEG
	src := image.NewRGBA(image.Rect(0, 0, 800, 600))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			src.SetRGBA(x, y, white)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode seed jpeg: %v", err)
	}
	seedB64 := base64.StdEncoding.EncodeToString(buf.Bytes())

	marks := []VisualMark{
		{ID: 1, Tag: "button", Text: "存为草稿", X: 100, Y: 100, W: 120, H: 40},
		{ID: 2, Tag: "input", Placeholder: "请输入标题", X: 50, Y: 20, W: 300, H: 36},
		{ID: 12, Tag: "div", Role: "tab", Text: "发布设置", Checked: true, X: 300, Y: 200, W: 90, H: 32},
	}

	outB64, err := DrawMarksOnJPEG(seedB64, marks, 800, 600, 80)
	if err != nil {
		t.Fatalf("DrawMarksOnJPEG failed: %v", err)
	}
	if outB64 == "" || outB64 == seedB64 {
		t.Fatalf("expected modified annotated JPEG output")
	}

	outBytes, err := base64.StdEncoding.DecodeString(outB64)
	if err != nil {
		t.Fatalf("decode output base64: %v", err)
	}
	decoded, format, err := image.Decode(bytes.NewReader(outBytes))
	if err != nil {
		t.Fatalf("decode output image: %v", err)
	}
	if format != "jpeg" {
		t.Fatalf("expected jpeg format, got %q", format)
	}
	if decoded.Bounds().Dx() != 800 || decoded.Bounds().Dy() != 600 {
		t.Fatalf("expected 800x600, got %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	// Verify pixel along mark 1's top border (110, 100) is no longer pure white
	r, g, b, _ := decoded.At(110, 100).RGBA()
	if r>>8 > 240 && g>>8 > 240 && b>>8 > 240 {
		t.Fatalf("expected colored border at (110,100), got rgb(%d,%d,%d)", r>>8, g>>8, b>>8)
	}
}

func TestFormatMarksIndex(t *testing.T) {
	marks := []VisualMark{
		{ID: 1, Tag: "button", Text: "提交"},
		{ID: 2, Tag: "input", Placeholder: "搜索", Disabled: true},
		{ID: 3, Tag: "div", Role: "checkbox", Text: "原创声明", Checked: true},
		{ID: 4, Tag: "body", Role: "textbox", Frame: "iframe#editor_ifr"},
	}
	got := FormatMarksIndex(marks)
	for _, want := range []string{
		`[1] <button> "提交"`,
		`[2] <input> placeholder="搜索" (disabled)`,
		`[3] <checkbox> "原创声明" (checked)`,
		`[4] <textbox> (in iframe)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("FormatMarksIndex missing %q in:\n%s", want, got)
		}
	}
}

func TestFormatMarksIndexPrioritizesModalControls(t *testing.T) {
	marks := []VisualMark{
		{ID: 1, Tag: "button", Text: "发布文章"},
		{ID: 2, Tag: "button", Text: "发布文章", InModal: true},
		{ID: 3, Tag: "button", Text: "取消", InModal: true},
	}
	got := FormatMarksIndex(marks)
	modalHeader := strings.Index(got, "[Active Modal/Dialog Controls]")
	bgHeader := strings.Index(got, "[Background Page Controls]")
	modalBtn := strings.Index(got, `[2] <button> "发布文章" (in modal)`)
	bgBtn := strings.Index(got, `[1] <button> "发布文章"`)
	if modalHeader < 0 || bgHeader < 0 || modalBtn < 0 || bgBtn < 0 {
		t.Fatalf("expected modal and background sections with in modal tag, got:\n%s", got)
	}
	if !(modalHeader < modalBtn && modalBtn < bgHeader && bgHeader < bgBtn) {
		t.Fatalf("expected modal controls listed before background controls, got:\n%s", got)
	}
}
