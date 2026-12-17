package automation

import (
	"context"
	"strings"
	"time"
)

// ClickOptions configures a click action on a resolved locator.
type ClickOptions struct {
	Button     string // left (default), right, middle
	ClickCount int    // 1 (default), 2 (double-click)
	Human      bool   // true (default) uses biomechanical mouse trajectory
}

// TypeOptions configures typing into a target (or currently focused element).
type TypeOptions struct {
	Clear    bool
	FromFile bool
	Mode     string // auto (default), human, insert
	Replace  []TextReplacement
}

// PasteOptions configures pasting plain text, Markdown, or rich HTML via CDP ClipboardEvent + fallback.
type PasteOptions struct {
	Text     string
	HTML     string
	FilePath string
	FromFile bool
	Clear    bool
}

// TextReplacement applies a literal replacement to text before typing it.
type TextReplacement struct {
	Find    string
	Replace string
}

// ApplyTextReplacements applies literal replacements in order.
func ApplyTextReplacements(text string, replacements []TextReplacement) string {
	for _, replacement := range replacements {
		if replacement.Find != "" {
			text = strings.ReplaceAll(text, replacement.Find, replacement.Replace)
		}
	}
	return text
}

// SelectOptions configures option selection on a <select> element.
type SelectOptions struct {
	Value string
	Label string
	Index *int
}

// ScrollOptions configures element or viewport scrolling.
type ScrollOptions struct {
	To     string // into_view, top, bottom
	DeltaX int
	DeltaY int
}

// TabSelector identifies a tab for switching.
type TabSelector struct {
	Alias         string
	Index         *int
	URLContains   string
	TitleContains string
	Latest        bool
	Main          bool
}

// CookieSpec describes a browser cookie for get/set/delete operations.
type CookieSpec struct {
	Name     string
	Value    string
	URL      string
	Domain   string
	Path     string
	Secure   bool
	HTTPOnly bool
	SameSite string
	Expires  float64
}

// ExtractField defines one sub-field inside ExtractList.
type ExtractField struct {
	Strategy string `json:"strategy,omitempty"` // css (default), xpath, text
	Query    string `json:"query,omitempty"`    // relative query inside item; empty = item itself
	Source   string `json:"source,omitempty"`   // text (default), html, value, attr
	Attr     string `json:"attr,omitempty"`
}

// Driver abstracts all low-level browser capabilities required by the automation engine.
// Session implements this interface against real Chrome CDP; tests inject a deterministic mock.
type Driver interface {
	// Navigation
	Navigate(ctx context.Context, url, waitUntil string, settleMs int) error
	Reload(ctx context.Context, ignoreCache bool, waitUntil string, settleMs int) error
	GoBack(ctx context.Context, waitUntil string, settleMs int) error
	GoForward(ctx context.Context, waitUntil string, settleMs int) error
	WaitSettle(ctx context.Context, settle, timeout time.Duration) error

	// Element Interactions (operating on a single concrete Locator; Runner handles fallback chain & Auto-Wait)
	Click(ctx context.Context, loc Locator, frame string, opts ClickOptions) error
	Hover(ctx context.Context, loc Locator, frame string) error
	Type(ctx context.Context, loc *Locator, frame string, text string, opts TypeOptions) error
	Paste(ctx context.Context, loc *Locator, frame string, opts PasteOptions) error
	PressKey(ctx context.Context, keyCombo string, repeat int) error
	SelectOption(ctx context.Context, loc Locator, frame string, opts SelectOptions) error
	SetChecked(ctx context.Context, loc Locator, frame string, checked bool) error
	UploadFile(ctx context.Context, loc Locator, frame string, paths []string) error
	Scroll(ctx context.Context, loc *Locator, frame string, opts ScrollOptions) error
	DragDrop(ctx context.Context, from, to Locator, frame string, steps int) error

	// Condition & Observation Primitives
	CheckLocatorState(ctx context.Context, loc Locator, frame, state string) (bool, error)
	CountLocator(ctx context.Context, loc Locator, frame string) (int, error)
	ExtractScalar(ctx context.Context, loc *Locator, frame, source, attr string) (string, error)
	ExtractList(ctx context.Context, itemLoc Locator, frame string, fields map[string]ExtractField, singleSource, singleAttr string, limit int) ([]any, error)
	CurrentURL(ctx context.Context) (string, error)
	PageTitle(ctx context.Context) (string, error)

	// Browser Context Management
	NewTab(ctx context.Context, url, alias string) error
	SwitchTab(ctx context.Context, sel TabSelector) error
	CloseTab(ctx context.Context, alias string) error
	WaitNewTab(ctx context.Context, timeout time.Duration, alias string, autoSwitch bool) error
	TabCount() int
	SwitchFrame(ctx context.Context, frameSelector, urlContains string, main bool) error
	SetDialogPolicy(policy DialogPolicy)

	// Cookies & Web Storage
	GetCookies(ctx context.Context, urls []string) ([]CookieSpec, error)
	SetCookie(ctx context.Context, cookie CookieSpec) error
	DeleteCookies(ctx context.Context, name, rawURL, domain, path string) error
	GetStorageItem(ctx context.Context, area, key string) (string, bool, error)
	SetStorageItem(ctx context.Context, area, key, value string, remove bool) error

	// Diagnostics & Media
	Screenshot(ctx context.Context, fullPage bool) (string, error)
	AXTreeSnippet(ctx context.Context, maxChars int) (string, error)
}
