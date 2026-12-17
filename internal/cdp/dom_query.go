package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ExtractFieldSpec describes one field to extract from each matched list item.
type ExtractFieldSpec struct {
	Strategy string `json:"strategy,omitempty"` // css (default), xpath, text
	Query    string `json:"query,omitempty"`    // relative selector inside item; empty = item itself
	Source   string `json:"source,omitempty"`   // text (default), html, value, attr
	Attr     string `json:"attr,omitempty"`     // attribute name when source == "attr"
}

// EvalInContext evaluates a JS expression via Runtime.evaluate (without Runtime.enable)
// in the specified execution context (0 = main page default world) and returns the raw JSON value.
func (c *Client) EvalInContext(ctx context.Context, contextID int64, expression string) (json.RawMessage, error) {
	params := map[string]any{
		"expression":    expression,
		"returnByValue": true,
	}
	if contextID > 0 {
		params["contextId"] = contextID
	}
	var res struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception,omitempty"`
		} `json:"exceptionDetails,omitempty"`
	}
	if err := c.Call(ctx, "Runtime.evaluate", params, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		detail := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			detail = res.ExceptionDetails.Exception.Description
		}
		return nil, fmt.Errorf("js eval exception: %s", detail)
	}
	return res.Result.Value, nil
}

// EvalAsyncInContext evaluates an async JS expression (Promise) via Runtime.evaluate
// with awaitPromise=true (without Runtime.enable) and returns the resolved raw JSON value.
func (c *Client) EvalAsyncInContext(ctx context.Context, contextID int64, expression string) (json.RawMessage, error) {
	params := map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
	}
	if contextID > 0 {
		params["contextId"] = contextID
	}
	var res struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception,omitempty"`
		} `json:"exceptionDetails,omitempty"`
	}
	if err := c.Call(ctx, "Runtime.evaluate", params, &res); err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		detail := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			detail = res.ExceptionDetails.Exception.Description
		}
		return nil, fmt.Errorf("js async eval exception: %s", detail)
	}
	return res.Result.Value, nil
}

// EvalBoolInContext evaluates a JS expression in contextID and decodes a boolean result.
func (c *Client) EvalBoolInContext(ctx context.Context, contextID int64, expression string) (bool, error) {
	raw, err := c.EvalInContext(ctx, contextID, expression)
	if err != nil {
		return false, err
	}
	if len(raw) == 0 {
		return false, nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err != nil {
		return false, nil
	}
	return b, nil
}

// EvalStringInContext evaluates a JS expression in contextID and decodes a string result.
func (c *Client) EvalStringInContext(ctx context.Context, contextID int64, expression string) (string, error) {
	raw, err := c.EvalInContext(ctx, contextID, expression)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	return strings.TrimSpace(string(raw)), nil
}

// jsQueryHelpers provides self-contained DOM query helpers supporting CSS, XPath,
// visible text matching, and recursive Open Shadow DOM piercing.
const jsQueryHelpers = `
const __isVis = (node) => {
	if (!node || node.nodeType !== 1) return false;
	const style = window.getComputedStyle(node);
	if (!style || style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity || "1") === 0) return false;
	const r = node.getBoundingClientRect();
	return r.width > 0 && r.height > 0;
};
const __collectRoots = (root, pierce) => {
	const roots = [root];
	if (!pierce) return roots;
	const queue = [root];
	while (queue.length > 0) {
		const cur = queue.shift();
		const all = cur.querySelectorAll ? cur.querySelectorAll("*") : [];
		for (const el of all) {
			if (el.shadowRoot) {
				roots.push(el.shadowRoot);
				queue.push(el.shadowRoot);
			}
		}
	}
	return roots;
};
const __queryAll = (root, strategy, query, exact, pierce) => {
	const st = (strategy || "css").toLowerCase();
	if (st === "css") {
		const out = [];
		const seen = new Set();
		for (const r of __collectRoots(root, pierce)) {
			try {
				for (const el of r.querySelectorAll(query)) {
					if (!seen.has(el)) { seen.add(el); out.push(el); }
				}
			} catch (_) {}
		}
		return out;
	}
	if (st === "xpath") {
		const out = [];
		const doc = root.ownerDocument || document;
		const snap = doc.evaluate(query, root, null, XPathResult.ORDERED_NODE_SNAPSHOT_TYPE, null);
		for (let i = 0; i < snap.snapshotLength; i++) {
			const n = snap.snapshotItem(i);
			if (n && n.nodeType === 1) out.push(n);
		}
		return out;
	}
	if (st === "text") {
		const want = String(query || "").trim();
		const wantLower = want.toLowerCase();
		const candidates = [];
		const seen = new Set();
		for (const r of __collectRoots(root, pierce)) {
			const all = r.querySelectorAll ? r.querySelectorAll("*") : [];
			for (const el of all) {
				if (el.tagName === "SCRIPT" || el.tagName === "STYLE" || el.tagName === "NOSCRIPT") continue;
				const txt = (el.innerText || el.textContent || "").trim();
				if (!txt) continue;
				const hit = exact ? (txt === want) : txt.toLowerCase().includes(wantLower);
				if (hit) {
					// Prefer leaf-most elements whose children do not already match
					let childMatches = false;
					for (const ch of el.children) {
						const ct = (ch.innerText || ch.textContent || "").trim();
						if (ct && (exact ? (ct === want) : ct.toLowerCase().includes(wantLower))) {
							childMatches = true;
							break;
						}
					}
					if (!childMatches) {
						const clickable = el.closest("button, a, [role='button'], [role='link'], [role='menuitem'], [role='tab'], input, label") || el;
						if (!seen.has(clickable)) {
							seen.add(clickable);
							candidates.push(clickable);
						}
					}
				}
			}
		}
		return candidates;
	}
	return [];
};
const __pickNth = (list, nth) => {
	if (!list || list.length === 0) return null;
	if (nth < 0) {
		const idx = list.length + nth;
		return idx >= 0 && idx < list.length ? list[idx] : null;
	}
	return nth < list.length ? list[nth] : null;
};
const __isTopMost = (node) => {
	if (!__isVis(node)) return false;
	const r = node.getBoundingClientRect();
	const cx = r.left + r.width / 2;
	const cy = r.top + r.height / 2;
	if (cx < 0 || cy < 0 || cx > window.innerWidth || cy > window.innerHeight) return false;
	const root = node.getRootNode ? node.getRootNode() : document;
	const hit = (root && root.elementFromPoint) ? root.elementFromPoint(cx, cy) : document.elementFromPoint(cx, cy);
	if (!hit) return false;
	return hit === node || node.contains(hit) || hit.contains(node);
};
const __pickVisibleFirst = (list, nth) => {
	if (!list || list.length === 0) return null;
	const vis = list.filter((n) => __isVis(n));
	if (vis.length > 1) {
		const top = vis.filter((n) => __isTopMost(n));
		if (top.length > 0) {
			return __pickNth(top, nth);
		}
	}
	if (vis.length > 0) {
		return __pickNth(vis, nth);
	}
	return __pickNth(list, nth);
};
`

// QueryTargetBox locates a target element, preferring visible matches when multiple
// DOM nodes match (e.g. a hidden closed modal's button vs the active visible modal's button),
// scrolls it into view if off-screen, and returns its viewport bounding box.
func (c *Client) QueryTargetBox(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool) (BoundingBox, bool, error) {
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el) return null;
		if (!__isVis(el)) {
			return { x: 0, y: 0, width: 0, height: 0, centerX: 0, centerY: 0, empty: true };
		}
		if (el.scrollIntoView) {
			el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
		}
		const r = el.getBoundingClientRect();
		if (r.width === 0 && r.height === 0) {
			return { x: r.left, y: r.top, width: 0, height: 0, centerX: r.left, centerY: r.top, empty: true };
		}
		// Reject targets occluded by a fixed modal backdrop/overlay so clicks never
		// pass through a mask onto a dimmed background button.
		if (!__isTopMost(el)) {
			const cx = r.left + r.width / 2;
			const cy = r.top + r.height / 2;
			const root = el.getRootNode ? el.getRootNode() : document;
			let hit = (root && root.elementFromPoint) ? root.elementFromPoint(cx, cy) : document.elementFromPoint(cx, cy);
			let occludedByFixedOverlay = false;
			for (let d = 0; hit && hit !== document.body && d < 10; d++, hit = hit.parentElement) {
				const hcs = window.getComputedStyle(hit);
				if (hcs && hcs.position === "fixed") {
					occludedByFixedOverlay = true;
					break;
				}
			}
			if (occludedByFixedOverlay) {
				return { x: r.left, y: r.top, width: 0, height: 0, centerX: cx, centerY: cy, empty: true };
			}
		}
		return {
			x: r.left,
			y: r.top,
			width: r.width,
			height: r.height,
			centerX: r.left + r.width / 2,
			centerY: r.top + r.height / 2,
			empty: false
		};
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth)

	raw, err := c.EvalInContext(ctx, contextID, expr)
	if err != nil {
		return BoundingBox{}, false, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return BoundingBox{}, false, nil
	}
	var res struct {
		X       float64 `json:"x"`
		Y       float64 `json:"y"`
		Width   float64 `json:"width"`
		Height  float64 `json:"height"`
		CenterX float64 `json:"centerX"`
		CenterY float64 `json:"centerY"`
		Empty   bool    `json:"empty"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return BoundingBox{}, false, fmt.Errorf("decode target box: %w", err)
	}
	return BoundingBox{
		X:       res.X,
		Y:       res.Y,
		Width:   res.Width,
		Height:  res.Height,
		CenterX: res.CenterX,
		CenterY: res.CenterY,
	}, true, nil
}

// CheckElementState checks whether the matched target satisfies state:
// "exists", "attached", "visible", "hidden", "enabled", "disabled", "checked".
func (c *Client) CheckElementState(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, state string) (bool, error) {
	st := strings.ToLower(strings.TrimSpace(state))
	if st == "" || st == "exists" {
		st = "attached"
	}
	expr := fmt.Sprintf(`(() => {
		%s
		const all = __queryAll(document, %s, %s, %t, %t);
		const el = __pickVisibleFirst(all, %d);
		const st = %s;
		if (st === "attached") return all.length > 0;
		if (st === "visible") return __isVis(el);
		if (st === "hidden") return !el || !__isVis(el);
		if (st === "enabled") return !!el && !el.disabled && el.getAttribute("aria-disabled") !== "true";
		if (st === "disabled") return !!el && (!!el.disabled || el.getAttribute("aria-disabled") === "true");
		if (st === "checked") return !!el && (!!el.checked || el.getAttribute("aria-checked") === "true");
		return !!el;
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, jsQuote(st))
	return c.EvalBoolInContext(ctx, contextID, expr)
}

// CountElements returns the number of elements matching the target query.
func (c *Client) CountElements(ctx context.Context, contextID int64, strategy, query string, exact, pierce bool) (int, error) {
	expr := fmt.Sprintf(`(() => {
		%s
		return __queryAll(document, %s, %s, %t, %t).length;
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce)
	raw, err := c.EvalInContext(ctx, contextID, expr)
	if err != nil {
		return 0, err
	}
	var count int
	if err := json.Unmarshal(raw, &count); err != nil {
		return 0, fmt.Errorf("decode element count: %w", err)
	}
	return count, nil
}

// FocusElement focuses the target element inside contextID and verifies that focus
// actually landed on the element (or a descendant), returning an error for non-focusable
// Click-to-Edit display containers so callers can click to activate edit mode.
func (c *Client) FocusElement(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool) error {
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el) return "NOT_FOUND";
		if (el.scrollIntoView) el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
		if (el.focus) el.focus();
		const active = document.activeElement;
		if (active === el || (active && el.contains && el.contains(active))) return "OK";
		return "NOT_FOCUSABLE";
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth)
	out, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return err
	}
	if out == "OK" {
		return nil
	}
	if out == "NOT_FOCUSABLE" {
		return fmt.Errorf("focus target (%s=%q) is not directly focusable", strategy, query)
	}
	return fmt.Errorf("focus target (%s=%q) not found", strategy, query)
}

// SetActiveInputValue atomically sets the value of document.activeElement if it is a
// writable native text <input> or <textarea> (e.g. revealed after clicking a Click-to-Edit
// widget or via an AX/Coords click). Returns (false, nil) for non-native elements.
func (c *Client) SetActiveInputValue(ctx context.Context, contextID int64, value string) (bool, error) {
	expr := fmt.Sprintf(`(() => {
		const el = document.activeElement;
		if (!el) return "NOT_NATIVE";
		const tag = (el.tagName || "").toUpperCase();
		if (tag !== "TEXTAREA" && tag !== "INPUT") return "NOT_NATIVE";
		if (tag === "INPUT") {
			const t = (el.type || "text").toLowerCase();
			const okTypes = { "": 1, text: 1, search: 1, url: 1, email: 1, tel: 1, password: 1, number: 1 };
			if (!okTypes[t]) return "NOT_NATIVE";
		}
		if (el.disabled || el.readOnly) return "ERR:active input is disabled or read-only";
		const proto = tag === "TEXTAREA" ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
		const desc = proto ? Object.getOwnPropertyDescriptor(proto, "value") : null;
		const val = %s;
		if (el._valueTracker && typeof el._valueTracker.setValue === "function") {
			el._valueTracker.setValue("");
		}
		if (desc && desc.set) {
			desc.set.call(el, val);
		} else {
			el.value = val;
		}
		try {
			el.dispatchEvent(new InputEvent("input", { bubbles: true, cancelable: true, inputType: "insertText", data: val }));
		} catch (_) {
			el.dispatchEvent(new Event("input", { bubbles: true }));
		}
		el.dispatchEvent(new Event("change", { bubbles: true }));
		return el.value === val ? "OK" : "ERR:active input value verification failed after set";
	})()`, jsQuote(value))
	out, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return false, err
	}
	if out == "OK" {
		return true, nil
	}
	if strings.HasPrefix(out, "ERR:") {
		return false, fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
	}
	return false, nil
}

// SetInputValue atomically sets the value of a native text <input> or <textarea> using
// framework-compatible (React/Vue/Angular) native prototype setters + input/change events,
// and self-verifies el.value === value. Returns (false, nil) for non-native elements
// (e.g. contenteditable rich-text editors) so callers can fall back to keyboard typing.
func (c *Client) SetInputValue(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, value string) (bool, error) {
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el) return "NOT_FOUND";
		const tag = (el.tagName || "").toUpperCase();
		if (tag !== "TEXTAREA" && tag !== "INPUT") return "NOT_NATIVE";
		if (tag === "INPUT") {
			const t = (el.type || "text").toLowerCase();
			const okTypes = { "": 1, text: 1, search: 1, url: 1, email: 1, tel: 1, password: 1, number: 1 };
			if (!okTypes[t]) return "NOT_NATIVE";
		}
		if (el.disabled || el.readOnly) return "ERR:target input is disabled or read-only";
		if (el.scrollIntoView) el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
		if (el.focus) el.focus();
		const proto = tag === "TEXTAREA" ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
		const desc = proto ? Object.getOwnPropertyDescriptor(proto, "value") : null;
		const val = %s;
		if (el._valueTracker && typeof el._valueTracker.setValue === "function") {
			el._valueTracker.setValue("");
		}
		if (desc && desc.set) {
			desc.set.call(el, val);
		} else {
			el.value = val;
		}
		try {
			el.dispatchEvent(new InputEvent("input", { bubbles: true, cancelable: true, inputType: "insertText", data: val }));
		} catch (_) {
			el.dispatchEvent(new Event("input", { bubbles: true }));
		}
		el.dispatchEvent(new Event("change", { bubbles: true }));
		return el.value === val ? "OK" : "ERR:input value verification failed after set";
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, jsQuote(value))
	out, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return false, err
	}
	switch {
	case out == "OK":
		return true, nil
	case out == "NOT_NATIVE":
		return false, nil
	case out == "NOT_FOUND":
		return false, fmt.Errorf("type target (%s=%q) not found", strategy, query)
	case strings.HasPrefix(out, "ERR:"):
		return false, fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
	default:
		return false, nil
	}
}

// ClickElementJS dispatches a DOM click on an element inside contextID (preferring visible matches; used for iframe nodes).
func (c *Client) ClickElementJS(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool) error {
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el || !__isVis(el)) return false;
		if (el.scrollIntoView) el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
		el.click();
		return true;
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth)
	ok, err := c.EvalBoolInContext(ctx, contextID, expr)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("click target (%s=%q) not found", strategy, query)
	}
	return nil
}

// SetChecked idempotently sets a checkbox/radio element's checked state and emits input/change events.
func (c *Client) SetChecked(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, checked bool) error {
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el) return "ERR:element not found";
		const want = %t;
		const cur = !!el.checked || el.getAttribute("aria-checked") === "true";
		if (cur !== want) {
			if (typeof el.click === "function") {
				el.click();
			} else {
				el.checked = want;
				el.dispatchEvent(new Event("input", { bubbles: true }));
				el.dispatchEvent(new Event("change", { bubbles: true }));
			}
		}
		return "OK";
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, checked)
	out, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return err
	}
	if strings.HasPrefix(out, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
	}
	return nil
}

// SelectOptionAdvanced selects an option on a <select> element by value, visible label, or zero-based index.
func (c *Client) SelectOptionAdvanced(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, value, label string, index *int) error {
	idxVal := -1
	if index != nil {
		idxVal = *index
	}
	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el || el.tagName !== "SELECT") return "ERR:select element not found";
		const wantVal = %s;
		const wantLabel = %s;
		const wantIdx = %d;
		let matched = null;
		if (wantIdx >= 0 && wantIdx < el.options.length) {
			matched = el.options[wantIdx];
		}
		if (!matched && wantVal !== "") {
			for (const opt of el.options) {
				if (opt.value === wantVal) { matched = opt; break; }
			}
		}
		if (!matched && wantLabel !== "") {
			for (const opt of el.options) {
				if ((opt.textContent || "").trim() === wantLabel.trim()) { matched = opt; break; }
			}
		}
		if (!matched && wantVal !== "") {
			for (const opt of el.options) {
				if ((opt.textContent || "").trim() === wantVal.trim()) { matched = opt; break; }
			}
		}
		if (!matched) return "ERR:option not found";
		const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, "value")?.set;
		if (setter) setter.call(el, matched.value); else el.value = matched.value;
		el.dispatchEvent(new Event("input", { bubbles: true }));
		el.dispatchEvent(new Event("change", { bubbles: true }));
		return "OK";
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, jsQuote(value), jsQuote(label), idxVal)
	out, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return err
	}
	if strings.HasPrefix(out, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
	}
	return nil
}

// ScrollTarget scrolls either a specific container/element or the window.
func (c *Client) ScrollTarget(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, to string, deltaX, deltaY int) error {
	toNorm := strings.ToLower(strings.TrimSpace(to))
	if strings.TrimSpace(query) != "" {
		expr := fmt.Sprintf(`(() => {
			%s
			const el = __pickVisibleFirst(__queryAll(document, %s, %s, %t, %t), %d);
			if (!el) return "ERR:scroll target not found";
			const to = %s;
			if (to === "into_view" || (to === "" && %d === 0 && %d === 0)) {
				el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
				return "OK";
			}
			if (to === "top") { el.scrollTop = 0; return "OK"; }
			if (to === "bottom") { el.scrollTop = el.scrollHeight; return "OK"; }
			el.scrollBy({ left: %d, top: %d, behavior: "instant" });
			return "OK";
		})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, jsQuote(toNorm), deltaX, deltaY, deltaX, deltaY)
		out, err := c.EvalStringInContext(ctx, contextID, expr)
		if err != nil {
			return err
		}
		if strings.HasPrefix(out, "ERR:") {
			return fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
		}
		return nil
	}

	var expr string
	switch toNorm {
	case "top":
		expr = `(() => { window.scrollTo({ top: 0, behavior: "instant" }); return true; })()`
	case "bottom":
		expr = `(() => { window.scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }); return true; })()`
	default:
		if deltaX == 0 && deltaY == 0 {
			deltaY = 600
		}
		expr = fmt.Sprintf(`(() => { window.scrollBy({ left: %d, top: %d, behavior: "instant" }); return true; })()`, deltaX, deltaY)
	}
	_, err := c.EvalBoolInContext(ctx, contextID, expr)
	return err
}

// ExtractScalar reads url, title, page text, or a matched element's text/html/value/attribute.
func (c *Client) ExtractScalar(ctx context.Context, contextID int64, strategy, query string, exact bool, nth int, pierce bool, source, attr string) (string, error) {
	src := strings.ToLower(strings.TrimSpace(source))
	if src == "url" {
		return c.EvalStringInContext(ctx, contextID, `window.location.href`)
	}
	if src == "title" {
		return c.EvalStringInContext(ctx, contextID, `document.title || ""`)
	}
	if strings.TrimSpace(query) == "" {
		if src == "html" {
			return c.EvalStringInContext(ctx, contextID, `document.documentElement ? document.documentElement.outerHTML : ""`)
		}
		return c.EvalStringInContext(ctx, contextID, `document.body ? (document.body.innerText || "") : ""`)
	}

	expr := fmt.Sprintf(`(() => {
		%s
		const el = __pickNth(__queryAll(document, %s, %s, %t, %t), %d);
		if (!el) return "__LOUKE_NOT_FOUND__";
		const src = %s;
		const attr = %s;
		if (src === "" || src === "text" || src === "innertext") return (el.innerText || el.textContent || "").trim();
		if (src === "value") return String(el.value ?? "");
		if (src === "html" || src === "innerhtml") return el.innerHTML || "";
		if (src === "attr") return String(el.getAttribute(attr) ?? "");
		return String(el.getAttribute(src) ?? "");
	})()`, jsQueryHelpers, jsQuote(strategy), jsQuote(query), exact, pierce, nth, jsQuote(src), jsQuote(attr))
	val, err := c.EvalStringInContext(ctx, contextID, expr)
	if err != nil {
		return "", err
	}
	if val == "__LOUKE_NOT_FOUND__" {
		return "", fmt.Errorf("extract target (%s=%q) not found", strategy, query)
	}
	return val, nil
}

// ExtractList extracts either scalar values or structured objects from every element matching itemQuery.
func (c *Client) ExtractList(ctx context.Context, contextID int64, itemStrategy, itemQuery string, exact, pierce bool, fields map[string]ExtractFieldSpec, singleSource, singleAttr string, limit int) ([]any, error) {
	fieldsJSON, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("marshal extract_list fields: %w", err)
	}
	expr := fmt.Sprintf(`(() => {
		%s
		const readNode = (el, src, attr) => {
			if (!el) return "";
			const s = (src || "text").toLowerCase();
			if (s === "text" || s === "innertext") return (el.innerText || el.textContent || "").trim();
			if (s === "value") return String(el.value ?? "");
			if (s === "html" || s === "innerhtml") return el.innerHTML || "";
			if (s === "attr") return String(el.getAttribute(attr || "") ?? "");
			return String(el.getAttribute(s) ?? "");
		};
		const items = __queryAll(document, %s, %s, %t, %t);
		const lim = %d > 0 ? Math.min(items.length, %d) : items.length;
		const fields = %s;
		const fieldKeys = fields ? Object.keys(fields) : [];
		const out = [];
		for (let i = 0; i < lim; i++) {
			const item = items[i];
			if (fieldKeys.length === 0) {
				out.push(readNode(item, %s, %s));
			} else {
				const row = {};
				for (const k of fieldKeys) {
					const spec = fields[k] || {};
					let target = item;
					if (spec.query) {
						const found = __queryAll(item, spec.strategy || "css", spec.query, false, %t);
						target = found.length > 0 ? found[0] : null;
					}
					row[k] = readNode(target, spec.source || "text", spec.attr || "");
				}
				out.push(row);
			}
		}
		return out;
	})()`, jsQueryHelpers, jsQuote(itemStrategy), jsQuote(itemQuery), exact, pierce, limit, limit, string(fieldsJSON), jsQuote(singleSource), jsQuote(singleAttr), pierce)

	raw, err := c.EvalInContext(ctx, contextID, expr)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return []any{}, nil
	}
	var out []any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode extract_list result: %w", err)
	}
	return out, nil
}

// GetPageSettleSignature returns a compact signature of readyState, URL, and DOM text/node count
// used for DOM-settle waiting without Runtime.enable.
func (c *Client) GetPageSettleSignature(ctx context.Context, contextID int64) (string, error) {
	expr := `(() => {
		const rs = document.readyState || "";
		const href = window.location.href || "";
		const count = document.querySelectorAll ? document.querySelectorAll("*").length : 0;
		const textLen = document.body ? (document.body.innerText || "").length : 0;
		return rs + "|" + href + "|" + count + "|" + textLen;
	})()`
	return c.EvalStringInContext(ctx, contextID, expr)
}

// SetFileInputFiles sets one or more files on a unique matching file input element.
func (c *Client) SetFileInputFiles(ctx context.Context, selector string, paths []string) error {
	if len(paths) == 0 {
		return fmt.Errorf("upload_file requires at least one file path")
	}
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.Call(ctx, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil {
		return fmt.Errorf("get file input document: %w", err)
	}
	var matches struct {
		NodeIDs []int64 `json:"nodeIds"`
	}
	query := map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": `input[type="file"]:is(` + selector + `)`,
	}
	if err := c.Call(ctx, "DOM.querySelectorAll", query, &matches); err != nil {
		return fmt.Errorf("query file input: %w", err)
	}
	if len(matches.NodeIDs) != 1 {
		return fmt.Errorf("upload_file needs exactly one matching file input, found %d", len(matches.NodeIDs))
	}
	if err := c.Call(ctx, "DOM.setFileInputFiles", map[string]any{
		"nodeId": matches.NodeIDs[0],
		"files":  paths,
	}, nil); err != nil {
		return err
	}
	// Best-effort: dispatch bubbling input/change events so React/Vue/custom upload wrappers
	// that listen at document/container level always observe the newly attached FileList.
	selExpr := `input[type="file"]:is(` + selector + `)`
	dispatchJS := fmt.Sprintf(`(() => {
		try {
			const el = document.querySelector(%s);
			if (el) {
				el.dispatchEvent(new Event('input', { bubbles: true }));
				el.dispatchEvent(new Event('change', { bubbles: true }));
			}
		} catch (_) {}
		return true;
	})()`, jsQuote(selExpr))
	_, _ = c.EvalBoolInContext(ctx, 0, dispatchJS)
	return nil
}

// SetFileInputFilesByBackendNode injects local file paths directly into a file input identified by backendNodeId
// (used with Page.fileChooserOpened interception for dynamically created <input type="file"> elements).
func (c *Client) SetFileInputFilesByBackendNode(ctx context.Context, backendNodeID int64, paths []string) error {
	if backendNodeID <= 0 {
		return fmt.Errorf("upload_file backendNodeId must be positive")
	}
	if len(paths) == 0 {
		return fmt.Errorf("upload_file requires at least one file path")
	}
	return c.Call(ctx, "DOM.setFileInputFiles", map[string]any{
		"backendNodeId": backendNodeID,
		"files":         paths,
	}, nil)
}
