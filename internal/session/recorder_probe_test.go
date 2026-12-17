package session

import (
	"context"
	"testing"

	"browserd/internal/automation"
	"browserd/internal/domprune"
)

func TestIsBrittlePositionalCSS(t *testing.T) {
	brittle := []string{
		"div > div > div > div:nth-of-type(2) > button:nth-of-type(2)",
		"div > div:nth-of-type(3) > div > div:nth-of-type(2) > button:nth-of-type(4)",
		"table > tbody > tr > td:nth-of-type(7) > a",
		"nz-spin > div > div > p:nth-of-type(3) > a",
	}
	for _, s := range brittle {
		if !isBrittlePositionalCSS(s) {
			t.Errorf("expected brittle positional CSS: %q", s)
		}
	}

	stable := []string{
		"#submit-btn",
		`button[data-testid="import"]`,
		`input[type="file"]`,
		".modal-footer > button.primary",
		"button",
	}
	for _, s := range stable {
		if isBrittlePositionalCSS(s) {
			t.Errorf("expected stable CSS: %q", s)
		}
	}
}

func TestPrioritizeRecordedLocatorsDropsBrittleWhenSemanticPresent(t *testing.T) {
	locs := []automation.Locator{
		{CSS: "div > div:nth-of-type(3) > div > div:nth-of-type(2) > button:nth-of-type(2)"},
		{XPath: "//button[normalize-space(.)='完成']"},
		{Text: "完成", Exact: true},
	}
	got := prioritizeRecordedLocators(locs)
	if len(got) != 2 {
		t.Fatalf("expected 2 semantic locators (brittle dropped), got %d: %+v", len(got), got)
	}
	if got[0].XPath != "//button[normalize-space(.)='完成']" || got[1].Text != "完成" {
		t.Fatalf("unexpected ordering: %+v", got)
	}

	// Icon-only element with no semantic locator should keep its positional CSS
	iconOnly := []automation.Locator{
		{CSS: "div > div > button:nth-of-type(1)"},
		{Coords: &automation.CoordsLocator{X: 10, Y: 20, W: 24, H: 24}},
	}
	gotIcon := prioritizeRecordedLocators(iconOnly)
	if len(gotIcon) != 2 || gotIcon[0].CSS != "div > div > button:nth-of-type(1)" {
		t.Fatalf("expected brittle CSS preserved for icon-only button, got %+v", gotIcon)
	}
}

func TestProbeTargetSoMPrioritizesSemanticOverBrittleCSS(t *testing.T) {
	s := &Session{
		lastRefSource: "som",
		LastMarks: map[int]domprune.VisualMark{
			7: {
				Tag:      "button",
				Text:     "开始导入",
				Selector: "div > div:nth-of-type(3) > div > div:nth-of-type(2) > button:nth-of-type(4)",
			},
		},
	}
	tgt, hint := s.ProbeTarget(context.Background(), 7, "", "", 0, 0, 0, 0)
	if tgt == nil || hint != "开始导入" {
		t.Fatalf("unexpected ProbeTarget result: tgt=%+v hint=%q", tgt, hint)
	}
	if len(tgt.Any) != 2 {
		t.Fatalf("expected 2 semantic locators without brittle CSS, got %+v", tgt.Any)
	}
	if tgt.Any[0].XPath != "//button[normalize-space(.)='开始导入']" {
		t.Fatalf("expected button XPath first, got %+v", tgt.Any[0])
	}
	if tgt.Any[1].Text != "开始导入" || !tgt.Any[1].Exact {
		t.Fatalf("expected exact text second, got %+v", tgt.Any[1])
	}
}

func TestProbeTargetSoMNativeInputPrefersPlaceholderCSSOverDynamicValueAX(t *testing.T) {
	s := &Session{
		lastRefSource: "som",
		LastMarks: map[int]domprune.VisualMark{
			3: {
				Tag:         "input",
				Role:        "textbox",
				Text:        "Some Dynamic Sample Title",
				Placeholder: "Enter article title",
				Selector:    "div > div:nth-of-type(2) > input",
			},
		},
	}
	tgt, _ := s.ProbeTarget(context.Background(), 3, "", "", 0, 0, 0, 0)
	if tgt == nil {
		t.Fatalf("expected non-nil target")
	}
	wantCSS := `input[placeholder="Enter article title"]`
	if tgt.CSS != wantCSS {
		t.Fatalf("expected single stable CSS %q (no brittle CSS / no dynamic AX), got %+v", wantCSS, tgt)
	}
	if len(tgt.Any) != 0 || tgt.AX != nil || tgt.Text != "" {
		t.Fatalf("expected no dynamic AX/Text fallback when stable placeholder CSS exists, got %+v", tgt)
	}
}

func TestPrioritizeRecordedLocatorsDropsTextboxAXWhenStableCSSPresent(t *testing.T) {
	locs := []automation.Locator{
		{AX: &automation.AXLocator{Role: "textbox", Name: "Dynamic Article Title", Exact: true}},
		{CSS: `input[placeholder="Enter title"]`},
	}
	got := prioritizeRecordedLocators(locs)
	if len(got) != 1 || got[0].CSS != `input[placeholder="Enter title"]` {
		t.Fatalf("expected only stable CSS (textbox AX dropped), got %+v", got)
	}

	// Button AX should still be preserved alongside stable CSS
	btnLocs := []automation.Locator{
		{CSS: `button.submit-btn`},
		{AX: &automation.AXLocator{Role: "button", Name: "Submit", Exact: true}},
	}
	gotBtn := prioritizeRecordedLocators(btnLocs)
	if len(gotBtn) != 2 {
		t.Fatalf("expected button AX preserved alongside CSS, got %+v", gotBtn)
	}
}

func TestProbeTargetSoMRoleTextboxNeverEmitsDynamicTextLocator(t *testing.T) {
	s := &Session{
		lastRefSource: "som",
		LastMarks: map[int]domprune.VisualMark{
			5: {
				Tag:      "div",
				Role:     "textbox",
				Text:     "Some Dynamic Body First Line",
				Selector: `[contenteditable="true"][role="textbox"]`,
			},
		},
	}
	tgt, _ := s.ProbeTarget(context.Background(), 5, "", "", 0, 0, 0, 0)
	if tgt == nil || tgt.CSS != `[contenteditable="true"][role="textbox"]` || len(tgt.Any) != 0 {
		t.Fatalf("expected only stable CSS for role=textbox div, got %+v", tgt)
	}
}

func TestProbeTargetSoMInModalScopesButtonToDialog(t *testing.T) {
	s := &Session{
		lastRefSource: "som",
		LastMarks: map[int]domprune.VisualMark{
			9: {
				Tag:      "button",
				Role:     "button",
				Text:     "发布文章",
				InModal:  true,
				Selector: "div > div:nth-of-type(2) > button:nth-of-type(4)",
			},
		},
	}
	tgt, _ := s.ProbeTarget(context.Background(), 9, "", "", 0, 0, 0, 0)
	if tgt == nil {
		t.Fatalf("expected non-nil target")
	}
	if tgt.XPath == "" || len(tgt.Any) != 0 || tgt.Text != "" || tgt.AX != nil {
		t.Fatalf("expected single modal-scoped XPath without unscoped fallback, got %+v", tgt)
	}
	if wantSub := "@role='dialog'"; !containsStr(tgt.XPath, wantSub) || !containsStr(tgt.XPath, "//button[normalize-space(.)='发布文章']") {
		t.Fatalf("expected modal-scoped button xpath, got %q", tgt.XPath)
	}
}

func TestPrioritizeRecordedLocators_DemotesAndDropsAmbiguousGenericCSS(t *testing.T) {
	locs := []automation.Locator{
		{CSS: "input.hidden"},
		{CSS: `input[type="file"][accept="image/*"]`},
	}
	counts := map[string]int{
		"input.hidden":                        3,
		`input[type="file"][accept="image/*"]`: 1,
	}
	got := prioritizeRecordedLocatorsWithCounts(locs, counts)
	if len(got) != 1 {
		t.Fatalf("expected ambiguous generic input.hidden to be dropped, got %+v", got)
	}
	if got[0].CSS != `input[type="file"][accept="image/*"]` {
		t.Fatalf("expected unique accept selector first, got %+v", got[0])
	}

	// Even when CSS match counts are not probed (nil), generic utility CSS should be dropped
	// when a more specific stable CSS selector is present.
	gotUnprobed := prioritizeRecordedLocators(locs)
	if len(gotUnprobed) != 1 || gotUnprobed[0].CSS != `input[type="file"][accept="image/*"]` {
		t.Fatalf("expected generic utility input.hidden dropped even without counts, got %+v", gotUnprobed)
	}
}

func TestPrioritizeRecordedLocators_KeepsAmbiguousWhenSoleCandidate(t *testing.T) {
	locs := []automation.Locator{
		{CSS: "input.hidden"},
		{Coords: &automation.CoordsLocator{X: 10, Y: 20, W: 10, H: 10}},
	}
	counts := map[string]int{"input.hidden": 2}
	got := prioritizeRecordedLocatorsWithCounts(locs, counts)
	if len(got) != 2 || got[0].CSS != "input.hidden" {
		t.Fatalf("expected sole generic CSS preserved as fallback, got %+v", got)
	}
}

func TestPrioritizeRecordedLocators_UniqueCSSBeatsAmbiguousCSS(t *testing.T) {
	locs := []automation.Locator{
		{CSS: ".btn-primary"},
		{CSS: "#publish-submit"},
	}
	counts := map[string]int{
		".btn-primary":    4,
		"#publish-submit": 1,
	}
	got := prioritizeRecordedLocatorsWithCounts(locs, counts)
	if len(got) != 2 || got[0].CSS != "#publish-submit" || got[1].CSS != ".btn-primary" {
		t.Fatalf("expected unique CSS before ambiguous CSS, got %+v", got)
	}
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
