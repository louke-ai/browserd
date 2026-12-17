package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// DOMNode represents a Blink DOM node returned by DOM.getDocument.
type DOMNode struct {
	NodeID          int64      `json:"nodeId"`
	BackendNodeID   int64      `json:"backendNodeId"`
	NodeType        int        `json:"nodeType"`
	NodeName        string     `json:"nodeName"`
	LocalName       string     `json:"localName"`
	NodeValue       string     `json:"nodeValue"`
	ChildNodeCount  int        `json:"childNodeCount,omitempty"`
	Children        []*DOMNode `json:"children,omitempty"`
	Attributes      []string   `json:"attributes,omitempty"`
	ShadowRoots     []*DOMNode `json:"shadowRoots,omitempty"`
	ContentDocument *DOMNode   `json:"contentDocument,omitempty"`
}

// BoundingBox holds the physical viewport rectangular geometry of an element.
type BoundingBox struct {
	CenterX float64 `json:"centerX"`
	CenterY float64 `json:"centerY"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
}

// GetDocument fetches the root DOM node with full iframe and Shadow-DOM penetration (pierce=true).
func (c *Client) GetDocument(ctx context.Context) (*DOMNode, error) {
	var res struct {
		Root *DOMNode `json:"root"`
	}
	params := map[string]interface{}{
		"depth":  -1,
		"pierce": true,
	}
	if err := c.Call(ctx, "DOM.getDocument", params, &res); err != nil {
		return nil, err
	}
	return res.Root, nil
}

// GetContentQuads retrieves the sub-pixel physical quad coordinates for a given backendNodeId.
func (c *Client) GetContentQuads(ctx context.Context, backendNodeID int64) ([]BoundingBox, error) {
	var res struct {
		Quads [][]float64 `json:"quads"`
	}
	params := map[string]interface{}{
		"backendNodeId": backendNodeID,
	}
	if err := c.Call(ctx, "DOM.getContentQuads", params, &res); err != nil {
		return nil, err
	}

	boxes := make([]BoundingBox, 0, len(res.Quads))
	for _, q := range res.Quads {
		if len(q) >= 8 {
			boxes = append(boxes, QuadToBoundingBox(q))
		}
	}
	return boxes, nil
}

// QuadToBoundingBox converts an 8-float polygon quad [x1, y1, x2, y2, x3, y3, x4, y4]
// into a standardized axis-aligned bounding box.
func QuadToBoundingBox(quad []float64) BoundingBox {
	minX := quad[0]
	maxX := quad[0]
	minY := quad[1]
	maxY := quad[1]

	for i := 0; i < 8; i += 2 {
		minX = math.Min(minX, quad[i])
		maxX = math.Max(maxX, quad[i])
		minY = math.Min(minY, quad[i+1])
		maxY = math.Max(maxY, quad[i+1])
	}

	return BoundingBox{
		X:       minX,
		Y:       minY,
		Width:   maxX - minX,
		Height:  maxY - minY,
		CenterX: (minX + maxX) / 2.0,
		CenterY: (minY + maxY) / 2.0,
	}
}

// Focus sends DOM.focus to activate input focus on a node.
func (c *Client) Focus(ctx context.Context, backendNodeID int64) error {
	params := map[string]interface{}{
		"backendNodeId": backendNodeID,
	}
	return c.Call(ctx, "DOM.focus", params, nil)
}

// GetNodeForLocation resolves the DOM backendNodeId and owning frameId at viewport CSS pixel (x, y).
func (c *Client) GetNodeForLocation(ctx context.Context, x, y int) (int64, string, error) {
	var res struct {
		BackendNodeID int64  `json:"backendNodeId"`
		FrameID       string `json:"frameId"`
	}
	params := map[string]interface{}{
		"x":                         x,
		"y":                         y,
		"includeUserAgentShadowDOM": true,
		"ignorePointerEventsNone":   false,
	}
	if err := c.Call(ctx, "DOM.getNodeForLocation", params, &res); err != nil {
		return 0, "", fmt.Errorf("DOM.getNodeForLocation(%d,%d): %w", x, y, err)
	}
	return res.BackendNodeID, res.FrameID, nil
}

// ScrollIntoViewIfNeeded brings an offscreen element into the viewport.
func (c *Client) ScrollIntoViewIfNeeded(ctx context.Context, backendNodeID int64) error {
	params := map[string]interface{}{
		"backendNodeId": backendNodeID,
	}
	return c.Call(ctx, "DOM.scrollIntoViewIfNeeded", params, nil)
}

// SetFileInput sets a file input directly, without opening Chromium's file chooser.
func (c *Client) SetFileInput(ctx context.Context, selector, path string) error {
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.Call(ctx, "DOM.getDocument", map[string]int{"depth": 0}, &doc); err != nil {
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
	return c.Call(ctx, "DOM.setFileInputFiles", map[string]any{
		"nodeId": matches.NodeIDs[0],
		"files":  []string{path},
	}, nil)
}

// InsertText inserts text directly into the currently focused element via CDP Input.insertText.
func (c *Client) InsertText(ctx context.Context, text string) error {
	return c.Call(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

// QuerySelectorBackendNode resolves the first element matching selector and returns its backendNodeId.
func (c *Client) QuerySelectorBackendNode(ctx context.Context, selector string) (int64, error) {
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.Call(ctx, "DOM.getDocument", map[string]int{"depth": 0}, &doc); err != nil {
		return 0, fmt.Errorf("get document: %w", err)
	}
	var match struct {
		NodeID int64 `json:"nodeId"`
	}
	if err := c.Call(ctx, "DOM.querySelector", map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": selector,
	}, &match); err != nil {
		return 0, fmt.Errorf("query selector %q: %w", selector, err)
	}
	if match.NodeID == 0 {
		return 0, fmt.Errorf("element matching selector %q not found", selector)
	}
	var desc struct {
		Node struct {
			BackendNodeID int64 `json:"backendNodeId"`
		} `json:"node"`
	}
	if err := c.Call(ctx, "DOM.describeNode", map[string]any{"nodeId": match.NodeID}, &desc); err != nil {
		return 0, fmt.Errorf("describe node for selector %q: %w", selector, err)
	}
	return desc.Node.BackendNodeID, nil
}

// DescribeNode fetches the DOMNode metadata (tag name and attributes) for a backendNodeId without Runtime.enable.
func (c *Client) DescribeNode(ctx context.Context, backendNodeID int64) (*DOMNode, error) {
	if backendNodeID <= 0 {
		return nil, fmt.Errorf("invalid backendNodeId %d", backendNodeID)
	}
	var desc struct {
		Node *DOMNode `json:"node"`
	}
	if err := c.Call(ctx, "DOM.describeNode", map[string]any{"backendNodeId": backendNodeID}, &desc); err != nil {
		return nil, fmt.Errorf("describe node %d: %w", backendNodeID, err)
	}
	if desc.Node == nil {
		return nil, fmt.Errorf("describe node %d returned empty node", backendNodeID)
	}
	return desc.Node, nil
}

// ResolveBackendNodeSelector resolves a backendNodeId via DOM.resolveNode + Runtime.callFunctionOn
// to a concrete "css=#id" (when unique) or deterministic positional XPath locator, without Runtime.enable.
func (c *Client) ResolveBackendNodeSelector(ctx context.Context, backendNodeID int64) (string, error) {
	if backendNodeID <= 0 {
		return "", fmt.Errorf("invalid backendNodeId %d", backendNodeID)
	}
	var res struct {
		Object struct {
			ObjectID string `json:"objectId"`
		} `json:"object"`
	}
	if err := c.Call(ctx, "DOM.resolveNode", map[string]any{"backendNodeId": backendNodeID}, &res); err != nil {
		return "", fmt.Errorf("resolve node %d: %w", backendNodeID, err)
	}
	objectID := strings.TrimSpace(res.Object.ObjectID)
	if objectID == "" {
		return "", fmt.Errorf("resolve node %d returned empty objectId", backendNodeID)
	}
	defer func() {
		_ = c.Call(ctx, "Runtime.releaseObject", map[string]any{"objectId": objectID}, nil)
	}()

	var fnRes struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	const jsFn = `function() {
		let el = this;
		if (!el || el.nodeType !== 1) return "";
		if (el.id && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(el.id)) {
			try {
				if (document.querySelectorAll("#" + CSS.escape(el.id)).length === 1) {
					return "css=#" + el.id;
				}
			} catch (_) {}
		}
		const parts = [];
		while (el && el.nodeType === 1) {
			let idx = 1;
			for (let sib = el.previousElementSibling; sib; sib = sib.previousElementSibling) {
				if (sib.nodeName === el.nodeName) idx++;
			}
			parts.unshift(el.nodeName.toLowerCase() + "[" + idx + "]");
			el = el.parentElement;
		}
		return "/" + parts.join("/");
	}`
	if err := c.Call(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId":            objectID,
		"functionDeclaration": jsFn,
		"returnByValue":       true,
	}, &fnRes); err != nil {
		return "", fmt.Errorf("compute selector for node %d: %w", backendNodeID, err)
	}
	if fnRes.ExceptionDetails != nil {
		return "", fmt.Errorf("compute selector exception: %s", fnRes.ExceptionDetails.Text)
	}
	val := strings.TrimSpace(fnRes.Result.Value)
	if val == "" {
		return "", fmt.Errorf("empty selector computed for node %d", backendNodeID)
	}
	return val, nil
}

// GetNodePlaceholder inspects a DOM node's placeholder / aria-placeholder / data-placeholder attributes.
func (c *Client) GetNodePlaceholder(ctx context.Context, backendNodeID int64) string {
	if backendNodeID <= 0 {
		return ""
	}
	var desc struct {
		Node struct {
			Attributes []string `json:"attributes"`
		} `json:"node"`
	}
	if err := c.Call(ctx, "DOM.describeNode", map[string]any{"backendNodeId": backendNodeID}, &desc); err != nil {
		return ""
	}
	attrs := desc.Node.Attributes
	for i := 0; i+1 < len(attrs); i += 2 {
		switch strings.ToLower(attrs[i]) {
		case "placeholder", "aria-placeholder", "data-placeholder", "aria-label":
			if v := strings.TrimSpace(attrs[i+1]); v != "" {
				return v
			}
		}
	}
	return ""
}

// FileInputInfo describes a file upload input element discovered in the DOM.
type FileInputInfo struct {
	Selector string
	Accept   string
}

// QueryFileInputs lists <input type="file"> elements on the current page with unique CSS selectors.
func (c *Client) QueryFileInputs(ctx context.Context) ([]FileInputInfo, error) {
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.Call(ctx, "DOM.getDocument", map[string]int{"depth": 0}, &doc); err != nil {
		return nil, err
	}
	var matches struct {
		NodeIDs []int64 `json:"nodeIds"`
	}
	if err := c.Call(ctx, "DOM.querySelectorAll", map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": `input[type="file"]`,
	}, &matches); err != nil {
		return nil, err
	}
	results := make([]FileInputInfo, 0, len(matches.NodeIDs))
	for _, nid := range matches.NodeIDs {
		var attrRes struct {
			Attributes []string `json:"attributes"`
		}
		if err := c.Call(ctx, "DOM.getAttributes", map[string]any{"nodeId": nid}, &attrRes); err != nil {
			continue
		}
		var id, name, cls, accept string
		for i := 0; i+1 < len(attrRes.Attributes); i += 2 {
			switch strings.ToLower(attrRes.Attributes[i]) {
			case "id":
				id = strings.TrimSpace(attrRes.Attributes[i+1])
			case "name":
				name = strings.TrimSpace(attrRes.Attributes[i+1])
			case "class":
				cls = strings.TrimSpace(attrRes.Attributes[i+1])
			case "accept":
				accept = strings.TrimSpace(attrRes.Attributes[i+1])
			}
		}
		selector := `input[type="file"]`
		switch {
		case id != "":
			selector = "#" + id
		case cls != "":
			parts := strings.Fields(cls)
			selector = "input." + strings.Join(parts, ".")
		case name != "":
			selector = fmt.Sprintf(`input[name=%q]`, name)
		case accept != "":
			selector = fmt.Sprintf(`input[accept=%q]`, accept)
		}
		results = append(results, FileInputInfo{Selector: selector, Accept: accept})
	}
	return results, nil
}

// IframeInfo describes an <iframe> element discovered in the main DOM (such as embedded rich-text editors).
type IframeInfo struct {
	Selector string
	Title    string
	Src      string
}

// QueryIframes lists up to 12 <iframe> elements on the current page with usable CSS selectors.
func (c *Client) QueryIframes(ctx context.Context) ([]IframeInfo, error) {
	var doc struct {
		Root struct {
			NodeID int64 `json:"nodeId"`
		} `json:"root"`
	}
	if err := c.Call(ctx, "DOM.getDocument", map[string]int{"depth": 0}, &doc); err != nil {
		return nil, err
	}
	var matches struct {
		NodeIDs []int64 `json:"nodeIds"`
	}
	if err := c.Call(ctx, "DOM.querySelectorAll", map[string]any{
		"nodeId":   doc.Root.NodeID,
		"selector": "iframe",
	}, &matches); err != nil {
		return nil, err
	}
	limit := len(matches.NodeIDs)
	if limit > 12 {
		limit = 12
	}
	results := make([]IframeInfo, 0, limit)
	for _, nid := range matches.NodeIDs[:limit] {
		var attrRes struct {
			Attributes []string `json:"attributes"`
		}
		if err := c.Call(ctx, "DOM.getAttributes", map[string]any{"nodeId": nid}, &attrRes); err != nil {
			continue
		}
		var id, name, title, src, cls string
		for i := 0; i+1 < len(attrRes.Attributes); i += 2 {
			switch strings.ToLower(attrRes.Attributes[i]) {
			case "id":
				id = strings.TrimSpace(attrRes.Attributes[i+1])
			case "name":
				name = strings.TrimSpace(attrRes.Attributes[i+1])
			case "title":
				title = strings.TrimSpace(attrRes.Attributes[i+1])
			case "src":
				src = strings.TrimSpace(attrRes.Attributes[i+1])
			case "class":
				cls = strings.TrimSpace(attrRes.Attributes[i+1])
			}
		}
		selector := "iframe"
		switch {
		case id != "":
			selector = "#" + id
		case name != "":
			selector = fmt.Sprintf(`iframe[name=%q]`, name)
		case title != "":
			selector = fmt.Sprintf(`iframe[title=%q]`, title)
		case cls != "":
			parts := strings.Fields(cls)
			if len(parts) > 0 {
				selector = "iframe." + parts[0]
			}
		}
		if len(src) > 80 {
			src = src[:77] + "..."
		}
		results = append(results, IframeInfo{Selector: selector, Title: title, Src: src})
	}
	return results, nil
}

func jsQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// EvalBool evaluates a JS expression in the page context and returns its boolean result.
func (c *Client) EvalBool(ctx context.Context, expression string) (bool, error) {
	var res struct {
		Result struct {
			Value interface{} `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	if err := c.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	}, &res); err != nil {
		return false, err
	}
	if res.ExceptionDetails != nil {
		return false, fmt.Errorf("js eval exception: %s", res.ExceptionDetails.Text)
	}
	b, _ := res.Result.Value.(bool)
	return b, nil
}

// EvalString evaluates a JS expression in the page context and returns its string result.
func (c *Client) EvalString(ctx context.Context, expression string) (string, error) {
	var res struct {
		Result struct {
			Value interface{} `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails,omitempty"`
	}
	if err := c.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
	}, &res); err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", fmt.Errorf("js eval exception: %s", res.ExceptionDetails.Text)
	}
	if res.Result.Value == nil {
		return "", nil
	}
	if s, ok := res.Result.Value.(string); ok {
		return s, nil
	}
	return fmt.Sprintf("%v", res.Result.Value), nil
}

// IsSelectorState checks whether selector matches state ("attached", "visible", "hidden").
func (c *Client) IsSelectorState(ctx context.Context, selector, state string) (bool, error) {
	if strings.TrimSpace(state) == "" {
		state = "attached"
	}
	expr := fmt.Sprintf(`(() => {
		const el = document.querySelector(%s);
		const st = %s;
		if (st === "attached") return !!el;
		const isVis = (node) => {
			if (!node) return false;
			const style = window.getComputedStyle(node);
			if (style.display === "none" || style.visibility === "hidden" || parseFloat(style.opacity || "1") === 0) return false;
			const r = node.getBoundingClientRect();
			return r.width > 0 && r.height > 0;
		};
		if (st === "visible") return isVis(el);
		if (st === "hidden") return !el || !isVis(el);
		return !!el;
	})()`, jsQuote(selector), jsQuote(strings.ToLower(strings.TrimSpace(state))))
	return c.EvalBool(ctx, expr)
}

// SelectOption selects an option on a <select> element by value or visible label and fires input/change events.
func (c *Client) SelectOption(ctx context.Context, selector, target string) error {
	expr := fmt.Sprintf(`(() => {
		const el = document.querySelector(%s);
		if (!el || el.tagName !== "SELECT") return "ERR:select element not found";
		const want = %s;
		let matched = null;
		for (const opt of el.options) {
			if (opt.value === want) { matched = opt; break; }
		}
		if (!matched) {
			for (const opt of el.options) {
				if ((opt.textContent || "").trim() === want.trim()) { matched = opt; break; }
			}
		}
		if (!matched) return "ERR:option not found: " + want;
		const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, "value")?.set;
		if (setter) setter.call(el, matched.value); else el.value = matched.value;
		el.dispatchEvent(new Event("input", { bubbles: true }));
		el.dispatchEvent(new Event("change", { bubbles: true }));
		return "OK";
	})()`, jsQuote(selector), jsQuote(target))
	out, err := c.EvalString(ctx, expr)
	if err != nil {
		return err
	}
	if strings.HasPrefix(out, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(out, "ERR:"))
	}
	return nil
}

// Scroll scrolls a target selector into view, or scrolls the window ("top", "bottom", or numeric pixel offset).
func (c *Client) Scroll(ctx context.Context, selector, target string) error {
	if strings.TrimSpace(selector) != "" {
		backendID, err := c.QuerySelectorBackendNode(ctx, selector)
		if err != nil {
			return err
		}
		return c.ScrollIntoViewIfNeeded(ctx, backendID)
	}
	t := strings.ToLower(strings.TrimSpace(target))
	var expr string
	switch t {
	case "", "bottom":
		expr = `(() => { window.scrollTo({ top: document.documentElement.scrollHeight, behavior: "instant" }); return true; })()`
	case "top":
		expr = `(() => { window.scrollTo({ top: 0, behavior: "instant" }); return true; })()`
	default:
		px, err := strconv.Atoi(t)
		if err != nil {
			return fmt.Errorf("invalid scroll target %q (expected 'top', 'bottom', or integer pixels)", target)
		}
		expr = fmt.Sprintf(`(() => { window.scrollBy({ top: %d, behavior: "instant" }); return true; })()`, px)
	}
	_, err := c.EvalBool(ctx, expr)
	return err
}

// ExtractValue reads the page URL or an element's text, value, or DOM attribute.
func (c *Client) ExtractValue(ctx context.Context, selector, attribute string) (string, error) {
	attr := strings.ToLower(strings.TrimSpace(attribute))
	if attr == "url" || (strings.TrimSpace(selector) == "" && attr == "") {
		return c.EvalString(ctx, `window.location.href`)
	}
	if strings.TrimSpace(selector) == "" {
		return c.EvalString(ctx, `document.body ? document.body.innerText : ""`)
	}
	expr := fmt.Sprintf(`(() => {
		const el = document.querySelector(%s);
		if (!el) return "__LOUKE_NOT_FOUND__";
		const attr = %s;
		if (!attr || attr === "text" || attr === "innertext") return (el.innerText || el.textContent || "").trim();
		if (attr === "value") return String(el.value ?? "");
		if (attr === "html" || attr === "innerhtml") return el.innerHTML || "";
		return String(el.getAttribute(attr) ?? "");
	})()`, jsQuote(selector), jsQuote(attr))
	val, err := c.EvalString(ctx, expr)
	if err != nil {
		return "", err
	}
	if val == "__LOUKE_NOT_FOUND__" {
		return "", fmt.Errorf("extract target selector %q not found", selector)
	}
	return val, nil
}
