package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"browserd/internal/automation"
)

// Paste implements automation.Driver by delegating to PasteContent.
func (s *Session) Paste(ctx context.Context, loc *automation.Locator, frame string, opts automation.PasteOptions) error {
	_, _, err := s.PasteContent(ctx, loc, frame, opts)
	return err
}

// PasteContent focuses an optional target (supporting same-origin iframe penetration), optionally clears it,
// and pastes plain text / Markdown / rich HTML via in-page CDP ClipboardEvent("paste") without touching the OS clipboard.
// If the active element does not handle synthetic paste events, it automatically falls back to
// document.execCommand('insertHTML') (for HTML on contenteditable) or CDP Input.insertText.
func (s *Session) PasteContent(ctx context.Context, loc *automation.Locator, frame string, opts automation.PasteOptions) (string, int, error) {
	_ = s.Activate(ctx)

	text := opts.Text
	htmlContent := opts.HTML
	if opts.FromFile || strings.TrimSpace(opts.FilePath) != "" {
		rawPath := strings.TrimSpace(opts.FilePath)
		if rawPath == "" {
			rawPath = strings.TrimSpace(text)
		}
		cleanPath := filepath.Clean(rawPath)
		if !filepath.IsAbs(cleanPath) {
			return "", 0, fmt.Errorf("paste file_path requires an absolute local file path")
		}
		info, err := os.Stat(cleanPath)
		if err != nil {
			return "", 0, fmt.Errorf("inspect paste file: %w", err)
		}
		if !info.Mode().IsRegular() {
			return "", 0, fmt.Errorf("paste file_path requires a regular file")
		}
		raw, err := os.ReadFile(cleanPath)
		if err != nil {
			return "", 0, fmt.Errorf("read paste file: %w", err)
		}
		content := string(raw)
		ext := strings.ToLower(filepath.Ext(cleanPath))
		if (ext == ".html" || ext == ".htm") && htmlContent == "" {
			htmlContent = content
			if text == "" {
				text = content
			}
		} else {
			text = content
		}
	}

	if text == "" && htmlContent == "" {
		return "", 0, fmt.Errorf("paste requires non-empty text, html, or file_path")
	}

	// Focus target element when specified
	client, ctxID, err := s.clientAndContextForFrame(ctx, frame)
	if err != nil {
		return "", 0, err
	}
	if loc != nil {
		if ctxID > 0 && loc.AX == nil && loc.Coords == nil {
			strategy, query, exact, nth, pierce, lErr := locatorQueryArgs(*loc)
			if lErr != nil {
				return "", 0, lErr
			}
			if err := client.FocusElement(ctx, ctxID, strategy, query, exact, nth, pierce); err != nil {
				return "", 0, err
			}
		} else {
			if err := s.Click(ctx, *loc, frame, automation.ClickOptions{Button: "left", ClickCount: 1, Human: true}); err != nil {
				return "", 0, err
			}
		}
		time.Sleep(80 * time.Millisecond)
	}

	if opts.Clear {
		if err := s.ExecutePressKey(ctx, "Control+a"); err != nil {
			return "", 0, fmt.Errorf("paste clear select all: %w", err)
		}
		if err := s.ExecutePressKey(ctx, "Backspace"); err != nil {
			return "", 0, fmt.Errorf("paste clear backspace: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	textJSON, err := json.Marshal(text)
	if err != nil {
		return "", 0, err
	}
	htmlJSON, err := json.Marshal(htmlContent)
	if err != nil {
		return "", 0, err
	}

	js := fmt.Sprintf(`(() => {
		const plainText = %s;
		const htmlText = %s;
		let el = document.activeElement;
		if (!el || el === document.documentElement) {
			el = document.body;
		}
		if (!el) return { ok: false, method: 'none', reason: 'no_active_element' };

		const measure = (node) => {
			if (!node) return 0;
			if (typeof node.value === 'string') return node.value.length;
			return ((node.innerHTML || '') + '|' + (node.innerText || node.textContent || '')).length;
		};

		const container = (el.closest && el.closest('.CodeMirror, .cm-editor, .monaco-editor, [contenteditable="true"], form')) || document.body;
		const beforeLen = measure(el);
		const beforeContainerLen = measure(container);
		let changed = false;

		try {
			const dt = new DataTransfer();
			if (plainText) dt.setData('text/plain', plainText);
			if (htmlText) dt.setData('text/html', htmlText);
			const evt = new ClipboardEvent('paste', {
				bubbles: true,
				cancelable: true,
				clipboardData: dt
			});
			el.dispatchEvent(evt);
			changed = (measure(el) !== beforeLen) || (measure(container) !== beforeContainerLen);
		} catch (_) {}

		// Only treat synthetic ClipboardEvent as succeeded when content actually changed;
		// editors like CodeMirror/Monaco may call preventDefault() yet ignore untrusted events,
		// in which case we MUST fall back to CDP Input.insertText.
		if (changed) {
			return { ok: true, method: 'clipboard_event' };
		}

		// Fallback 1: rich HTML insert for contenteditable / designMode editors
		const isEditable = el.isContentEditable || document.designMode === 'on';
		if (isEditable && htmlText) {
			try {
				if (document.execCommand('insertHTML', false, htmlText)) {
					if (measure(el) !== beforeLen) {
						return { ok: true, method: 'exec_command_html' };
					}
				}
			} catch (_) {}
		}

		return { ok: false, method: 'needs_insert_text' };
	})()`, string(textJSON), string(htmlJSON))

	charCount := len([]rune(text))
	if charCount == 0 {
		charCount = len([]rune(htmlContent))
	}

	raw, evalErr := client.EvalInContext(ctx, ctxID, js)
	if evalErr == nil && len(raw) > 0 {
		var res struct {
			OK     bool   `json:"ok"`
			Method string `json:"method"`
		}
		if json.Unmarshal(raw, &res) == nil && res.OK {
			return res.Method, charCount, nil
		}
	}

	// Fallback 2: universal CDP Input.insertText (handles plain <input>, <textarea>, and editors ignoring synthetic paste)
	insertPayload := text
	if insertPayload == "" {
		insertPayload = htmlContent
	}
	if err := client.InsertText(ctx, insertPayload); err != nil {
		return "", 0, fmt.Errorf("paste fallback insertText: %w", err)
	}
	return "insert_text_fallback", charCount, nil
}
