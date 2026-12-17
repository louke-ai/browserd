package session

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"browserd/internal/automation"
	"browserd/internal/cdp"
)

var dynamicIDRe = regexp.MustCompile(`(?i)^([0-9]+|[a-f0-9]{8,}|.*-[0-9]{4,}|.*_[0-9]{4,}|react-.*|rc-.*|el-id-.*|mui-.*)$`)

// ProbeTarget captures a multi-dimensional fallback Target (AX + stable CSS + XPath)
// for an element referenced by AXTree ref, selector, or coordinates.
// It is strictly best-effort and never uses Runtime.enable.
func (s *Session) ProbeTarget(ctx context.Context, ref int, selector, frame string, targetX, targetY, targetW, targetH float64) (*automation.Target, string) {
	var locs []automation.Locator
	seen := make(map[string]bool)
	addLoc := func(loc automation.Locator) {
		key := fmt.Sprintf("%s|%s|%v|%s|%s", loc.Strategy(), loc.CSS, loc.AX, loc.XPath, loc.Text)
		if loc.Strategy() == "" || seen[key] {
			return
		}
		seen[key] = true
		locs = append(locs, loc)
	}

	suggestedName := ""
	var backendNodeID int64
	var axRole, axName string

	// 1. Inspect SoM visual mark or AXTree node when ref is provided (following lastRefSource)
	if ref > 0 {
		s.mu.Lock()
		refSource := s.lastRefSource
		if refSource == "som" && s.LastMarks != nil {
			if mark, ok := s.LastMarks[ref]; ok {
				backendNodeID = mark.BackendNodeID
				tagLower := strings.ToLower(strings.TrimSpace(mark.Tag))
				axRole = strings.TrimSpace(mark.Role)
				roleLower := strings.ToLower(axRole)
				isNativeTextInput := tagLower == "input" || tagLower == "textarea"
				isTextInputControl := isNativeTextInput || roleLower == "textbox" || roleLower == "searchbox" || roleLower == "combobox"
				axName = strings.TrimSpace(mark.Text)
				placeholder := strings.TrimSpace(mark.Placeholder)
				hasStableInputCSS := false
				if mark.Selector != "" {
					addLoc(automation.Locator{CSS: mark.Selector})
					if isTextInputControl && !isBrittlePositionalCSS(mark.Selector) {
						hasStableInputCSS = true
					}
				}
				if isNativeTextInput && placeholder != "" {
					addLoc(automation.Locator{CSS: fmt.Sprintf(`%s[placeholder=%q]`, tagLower, placeholder)})
					hasStableInputCSS = true
				}
				// For clickable controls inside a floating modal/dialog, emit a modal-scoped XPath
				// and omit unscoped AX/Text locators so replay never clicks an identically-named
				// button dimmed behind the modal backdrop.
				modalScopedEmitted := false
				if mark.InModal && !isTextInputControl && axName != "" && len([]rune(axName)) <= 32 && !strings.Contains(axName, "'") {
					const modalAxis = "//*[@role='dialog' or @aria-modal='true' or self::dialog or contains(@class,'modal') or contains(@class,'dialog') or contains(@class,'Modal') or contains(@class,'Dialog')]"
					if tagLower == "button" || roleLower == "button" {
						addLoc(automation.Locator{XPath: fmt.Sprintf("%s//button[normalize-space(.)='%s']", modalAxis, axName)})
						modalScopedEmitted = true
					} else if tagLower == "a" || roleLower == "link" {
						addLoc(automation.Locator{XPath: fmt.Sprintf("%s//a[normalize-space(.)='%s']", modalAxis, axName)})
						modalScopedEmitted = true
					}
				}
				// For text input controls (<input>/<textarea>/role=textbox/searchbox/combobox),
				// never bind by dynamic Text value; and when a stable CSS selector is already available,
				// avoid emitting AX locators whose Name frequently reflects the field's current value.
				if !(isTextInputControl && hasStableInputCSS) && !modalScopedEmitted {
					if axRole != "" && axName != "" {
						addLoc(automation.Locator{
							AX: &automation.AXLocator{
								Role:  axRole,
								Name:  axName,
								Exact: true,
							},
						})
					}
					if !isTextInputControl {
						if axName != "" && len([]rune(axName)) <= 32 && !strings.Contains(axName, "'") {
							if tagLower == "button" || roleLower == "button" {
								addLoc(automation.Locator{XPath: fmt.Sprintf("//button[normalize-space(.)='%s']", axName)})
							} else if tagLower == "a" || roleLower == "link" {
								addLoc(automation.Locator{XPath: fmt.Sprintf("//a[normalize-space(.)='%s']", axName)})
							}
							addLoc(automation.Locator{Text: axName, Exact: true})
						} else if axName != "" && axRole == "" {
							addLoc(automation.Locator{Text: axName, Exact: true})
						}
					}
				}
				if suggestedName == "" {
					if axName != "" {
						suggestedName = axName
					} else if mark.Placeholder != "" {
						suggestedName = mark.Placeholder
					} else if mark.Tag != "" {
						suggestedName = mark.Tag
					}
				}
				if frame == "" && mark.Frame != "" {
					frame = mark.Frame
				}
				if targetX == 0 && targetY == 0 && (mark.W > 0 || mark.H > 0) {
					targetX = mark.X + mark.W/2
					targetY = mark.Y + mark.H/2
					targetW = mark.W
					targetH = mark.H
				}
			}
		} else if s.LastPruned != nil && s.LastPruned.RefMap != nil {
			if node, ok := s.LastPruned.RefMap[ref]; ok && node != nil {
				backendNodeID = node.BackendNodeID
				axRole = strings.TrimSpace(node.Role)
				axName = strings.TrimSpace(node.Name)
			}
		}
		s.mu.Unlock()

		if refSource != "som" && axRole != "" && axName != "" {
			addLoc(automation.Locator{
				AX: &automation.AXLocator{
					Role:  axRole,
					Name:  axName,
					Exact: true,
				},
			})
			suggestedName = axRole + "_" + axName
		}
	}

	// 2. Include caller-provided selector directly (supporting text=/text==/xpath=/css=/raw CSS)
	trimmedSel := strings.TrimSpace(selector)
	if trimmedSel != "" {
		lowerSel := strings.ToLower(trimmedSel)
		switch {
		case strings.HasPrefix(lowerSel, "text=="):
			txt := strings.TrimSpace(trimmedSel[len("text=="):])
			if txt != "" {
				addLoc(automation.Locator{Text: txt, Exact: true})
				if suggestedName == "" {
					suggestedName = txt
				}
			}
		case strings.HasPrefix(lowerSel, "text="):
			txt := strings.TrimSpace(trimmedSel[len("text="):])
			if txt != "" {
				addLoc(automation.Locator{Text: txt, Exact: false})
				if suggestedName == "" {
					suggestedName = txt
				}
			}
		case strings.HasPrefix(lowerSel, "xpath="):
			xp := strings.TrimSpace(trimmedSel[len("xpath="):])
			if xp != "" {
				addLoc(automation.Locator{XPath: xp})
			}
		case strings.HasPrefix(trimmedSel, "//") || strings.HasPrefix(trimmedSel, "(//"):
			addLoc(automation.Locator{XPath: trimmedSel})
		case strings.HasPrefix(lowerSel, "css="):
			cssSel := strings.TrimSpace(trimmedSel[len("css="):])
			if cssSel != "" {
				addLoc(automation.Locator{CSS: cssSel})
				if backendNodeID <= 0 && strings.TrimSpace(frame) == "" && s.CDPClient != nil {
					if bid, err := s.CDPClient.QuerySelectorBackendNode(ctx, cssSel); err == nil && bid > 0 {
						backendNodeID = bid
					}
				}
			}
		default:
			addLoc(automation.Locator{CSS: trimmedSel})
			if backendNodeID <= 0 && strings.TrimSpace(frame) == "" && s.CDPClient != nil {
				if bid, err := s.CDPClient.QuerySelectorBackendNode(ctx, trimmedSel); err == nil && bid > 0 {
					backendNodeID = bid
				}
			}
		}
	}

	// 3. Enrich with stable DOM attribute selectors via DOM.describeNode
	if backendNodeID > 0 && s.CDPClient != nil {
		if domNode, err := s.CDPClient.DescribeNode(ctx, backendNodeID); err == nil && domNode != nil {
			domLocs, domHint := buildStableLocatorsFromDOM(domNode, axRole, axName)
			for _, dl := range domLocs {
				addLoc(dl)
			}
			if suggestedName == "" && domHint != "" {
				suggestedName = domHint
			}
		}
	}

	// 4. Coordinate fallback only when no semantic/DOM locator exists
	if len(locs) == 0 && (targetX > 0 || targetY > 0) {
		addLoc(automation.Locator{
			Coords: &automation.CoordsLocator{
				X: targetX,
				Y: targetY,
				W: targetW,
				H: targetH,
			},
		})
	}

	if len(locs) == 0 {
		return nil, ""
	}
	var cssCounts map[string]int
	if len(locs) > 1 {
		if client, ctxID, cErr := s.clientAndContextForFrame(ctx, frame); cErr == nil && client != nil {
			cssCounts = probeCSSMatchCounts(ctx, client, ctxID, locs)
		}
	}
	locs = prioritizeRecordedLocatorsWithCounts(locs, cssCounts)

	frame = strings.TrimSpace(frame)
	if len(locs) == 1 {
		l := locs[0]
		return &automation.Target{
			CSS:    l.CSS,
			AX:     l.AX,
			Text:   l.Text,
			XPath:  l.XPath,
			Coords: l.Coords,
			Exact:  l.Exact,
			Nth:    l.Nth,
			Pierce: l.Pierce,
			Frame:  frame,
		}, suggestedName
	}

	return &automation.Target{
		Any:   locs,
		Frame: frame,
	}, suggestedName
}

// ResolveRefDOMLocator resolves a ref index (from SoM visual marks or pruned AXTree)
// to a concrete DOM locator (CSS, XPath, or Text) suitable for direct execution of DOM actions.
func (s *Session) ResolveRefDOMLocator(ctx context.Context, ref int, frame string) (automation.Locator, error) {
	if ref <= 0 {
		return automation.Locator{}, fmt.Errorf("ref must be positive integer")
	}
	var backendNodeID int64
	s.mu.Lock()
	if s.lastRefSource == "som" && s.LastMarks != nil {
		mark, ok := s.LastMarks[ref]
		s.mu.Unlock()
		if !ok {
			return automation.Locator{}, fmt.Errorf("ref index [%d] not found in current visual marks", ref)
		}
		if strings.TrimSpace(mark.Selector) != "" {
			return automation.Locator{CSS: strings.TrimSpace(mark.Selector)}, nil
		}
		if strings.TrimSpace(mark.Text) != "" {
			return automation.Locator{Text: strings.TrimSpace(mark.Text), Exact: true}, nil
		}
		return automation.Locator{}, fmt.Errorf("visual mark [%d] has no resolvable selector or text", ref)
	}
	if s.LastPruned == nil || s.LastPruned.RefMap == nil {
		s.mu.Unlock()
		return automation.Locator{}, fmt.Errorf("no pruned tree or visual marks available; call ax_tree or capture_marks first")
	}
	node, ok := s.LastPruned.RefMap[ref]
	if ok && node != nil {
		backendNodeID = node.BackendNodeID
	}
	s.mu.Unlock()
	if !ok || node == nil {
		return automation.Locator{}, fmt.Errorf("ref index [%d] not found in current page tree", ref)
	}

	if target, _ := s.ProbeTarget(ctx, ref, "", frame, 0, 0, 0, 0); target != nil {
		for _, loc := range target.InlineLocators() {
			if loc.CSS != "" || loc.XPath != "" {
				return loc, nil
			}
		}
	}

	if backendNodeID > 0 && s.CDPClient != nil {
		if rawSel, err := s.CDPClient.ResolveBackendNodeSelector(ctx, backendNodeID); err == nil && rawSel != "" {
			if strings.HasPrefix(rawSel, "css=") {
				return automation.Locator{CSS: strings.TrimPrefix(rawSel, "css=")}, nil
			}
			return automation.Locator{XPath: rawSel}, nil
		}
	}

	if axName := strings.TrimSpace(node.Name); axName != "" {
		return automation.Locator{Text: axName, Exact: true}, nil
	}
	return automation.Locator{}, fmt.Errorf("could not resolve DOM locator for ref [%d]", ref)
}

func buildStableLocatorsFromDOM(node *cdp.DOMNode, axRole, axName string) ([]automation.Locator, string) {
	if node == nil {
		return nil, ""
	}
	tag := strings.ToLower(strings.TrimSpace(node.LocalName))
	if tag == "" {
		tag = strings.ToLower(strings.TrimSpace(node.NodeName))
	}
	attrs := make(map[string]string, len(node.Attributes)/2)
	for i := 0; i+1 < len(node.Attributes); i += 2 {
		attrs[strings.ToLower(node.Attributes[i])] = strings.TrimSpace(node.Attributes[i+1])
	}

	var out []automation.Locator
	var hint string

	// High-stability test/semantic attributes
	for _, key := range []string{"data-testid", "data-test", "data-cy"} {
		if v := attrs[key]; v != "" {
			out = append(out, automation.Locator{CSS: fmt.Sprintf(`[%s=%q]`, key, v)})
			if hint == "" {
				hint = v
			}
		}
	}

	// Stable non-dynamic ID
	if id := attrs["id"]; id != "" && !dynamicIDRe.MatchString(id) && !strings.ContainsAny(id, " :.#[]") {
		out = append(out, automation.Locator{CSS: "#" + id})
		if hint == "" {
			hint = id
		}
	}

	// File input specialization
	if tag == "input" && strings.EqualFold(attrs["type"], "file") {
		if acc := attrs["accept"]; acc != "" {
			out = append(out, automation.Locator{CSS: fmt.Sprintf(`input[type="file"][accept=%q]`, acc)})
		} else {
			out = append(out, automation.Locator{CSS: `input[type="file"]`})
		}
		if hint == "" {
			hint = "file_input"
		}
	}

	// Form name / placeholder / aria-label
	if name := attrs["name"]; name != "" && tag != "" {
		out = append(out, automation.Locator{CSS: fmt.Sprintf(`%s[name=%q]`, tag, name)})
		if hint == "" {
			hint = name
		}
	}
	if ph := attrs["placeholder"]; ph != "" && tag != "" {
		out = append(out, automation.Locator{CSS: fmt.Sprintf(`%s[placeholder=%q]`, tag, ph)})
		if hint == "" {
			hint = tag + "_input"
		}
	}
	if aria := attrs["aria-label"]; aria != "" && tag != "" {
		out = append(out, automation.Locator{CSS: fmt.Sprintf(`%s[aria-label=%q]`, tag, aria)})
		if hint == "" {
			hint = aria
		}
	}

	// Rich-text contenteditable containers
	if strings.EqualFold(attrs["contenteditable"], "true") {
		if role := attrs["role"]; role != "" {
			out = append(out, automation.Locator{CSS: fmt.Sprintf(`[contenteditable="true"][role=%q]`, role)})
		} else {
			out = append(out, automation.Locator{CSS: `[contenteditable="true"]`})
		}
		if hint == "" {
			hint = "editor"
		}
	}

	// XPath text fallback for clickable controls when accessible name is known and short
	if axName != "" && len([]rune(axName)) <= 32 && !strings.Contains(axName, "'") {
		roleLower := strings.ToLower(axRole)
		if tag == "button" || roleLower == "button" {
			out = append(out, automation.Locator{XPath: fmt.Sprintf("//button[normalize-space(.)='%s']", axName)})
		} else if tag == "a" || roleLower == "link" {
			out = append(out, automation.Locator{XPath: fmt.Sprintf("//a[normalize-space(.)='%s']", axName)})
		}
	}

	return out, hint
}

// ProbeTargetAtPoint resolves the DOM node at viewport CSS coordinates (x, y) via CDP
// DOM.getNodeForLocation and synthesizes a multi-dimensional fallback Target for manual recording.
func (s *Session) ProbeTargetAtPoint(ctx context.Context, x, y float64) (*automation.Target, string) {
	var locs []automation.Locator
	seen := make(map[string]bool)
	addLoc := func(loc automation.Locator) {
		key := fmt.Sprintf("%s|%s|%v|%s|%s", loc.Strategy(), loc.CSS, loc.AX, loc.XPath, loc.Text)
		if loc.Strategy() == "" || seen[key] {
			return
		}
		seen[key] = true
		locs = append(locs, loc)
	}

	suggestedName := ""
	if s.CDPClient != nil {
		if bid, _, err := s.CDPClient.GetNodeForLocation(ctx, int(x), int(y)); err == nil && bid > 0 {
			if domNode, dErr := s.CDPClient.DescribeNode(ctx, bid); dErr == nil && domNode != nil {
				if domLocs, hint := buildStableLocatorsFromDOM(domNode, "", ""); len(domLocs) > 0 {
					for _, l := range domLocs {
						addLoc(l)
					}
					suggestedName = hint
				}
			}
			// Best-effort selector via ResolveBackendNodeSelector
			if sel, sErr := s.CDPClient.ResolveBackendNodeSelector(ctx, bid); sErr == nil && strings.TrimSpace(sel) != "" {
				sTrim := strings.TrimSpace(sel)
				if strings.HasPrefix(sTrim, "css=") {
					addLoc(automation.Locator{CSS: strings.TrimPrefix(sTrim, "css=")})
				} else if strings.HasPrefix(sTrim, "//") || strings.HasPrefix(sTrim, "(//") {
					addLoc(automation.Locator{XPath: sTrim})
				} else {
					addLoc(automation.Locator{CSS: sTrim})
				}
			}
		}
	}

	// Coordinate fallback ensures manual clicks on canvas/custom controls remain replayable.
	addLoc(automation.Locator{
		Coords: &automation.CoordsLocator{X: x, Y: y, W: 1, H: 1},
	})
	var cssCounts map[string]int
	if len(locs) > 1 {
		if client, ctxID := s.activeClientAndContext(); client != nil {
			cssCounts = probeCSSMatchCounts(ctx, client, ctxID, locs)
		}
	}
	locs = prioritizeRecordedLocatorsWithCounts(locs, cssCounts)

	tgt := &automation.Target{}
	if len(locs) == 1 {
		tgt.CSS = locs[0].CSS
		tgt.AX = locs[0].AX
		tgt.Text = locs[0].Text
		tgt.XPath = locs[0].XPath
		tgt.Coords = locs[0].Coords
	} else {
		tgt.Any = locs
	}
	return tgt, suggestedName
}

// ProbeFocusedTarget resolves the currently focused input/contenteditable element for manual text entry.
func (s *Session) ProbeFocusedTarget(ctx context.Context) (*automation.Target, string) {
	if s.CDPClient == nil {
		return nil, ""
	}
	const js = `(() => {
		const el = document.activeElement;
		if (!el || el === document.body || el === document.documentElement) return null;
		const id = el.id ? String(el.id).trim() : '';
		const name = el.getAttribute ? (el.getAttribute('name') || '') : '';
		const aria = el.getAttribute ? (el.getAttribute('aria-label') || '') : '';
		const ph = el.getAttribute ? (el.getAttribute('placeholder') || '') : '';
		const tag = (el.tagName || '').toLowerCase();
		const ce = el.isContentEditable === true;
		return { tag, id, name, aria, ph, ce };
	})()`
	client, ctxID := s.activeClientAndContext()
	if client == nil {
		return nil, ""
	}
	raw, err := client.EvalInContext(ctx, ctxID, js)
	if err != nil || len(raw) == 0 || string(raw) == "null" {
		return nil, ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, ""
	}
	tag, _ := m["tag"].(string)
	id, _ := m["id"].(string)
	name, _ := m["name"].(string)
	aria, _ := m["aria"].(string)
	ph, _ := m["ph"].(string)
	ce, _ := m["ce"].(bool)

	var locs []automation.Locator
	hint := ""
	if id != "" && !dynamicIDRe.MatchString(id) {
		locs = append(locs, automation.Locator{CSS: "#" + id})
		hint = id
	}
	if name != "" && tag != "" {
		locs = append(locs, automation.Locator{CSS: fmt.Sprintf(`%s[name=%q]`, tag, name)})
		if hint == "" {
			hint = name
		}
	}
	if aria != "" && tag != "" {
		locs = append(locs, automation.Locator{CSS: fmt.Sprintf(`%s[aria-label=%q]`, tag, aria)})
		if hint == "" {
			hint = aria
		}
	}
	if ph != "" && tag != "" {
		locs = append(locs, automation.Locator{CSS: fmt.Sprintf(`%s[placeholder=%q]`, tag, ph)})
		if hint == "" {
			hint = tag + "_input"
		}
	}
	if ce && len(locs) == 0 {
		locs = append(locs, automation.Locator{CSS: `[contenteditable="true"]`})
		hint = "editor"
	}
	if len(locs) == 0 {
		return nil, ""
	}
	if len(locs) == 1 {
		return &automation.Target{CSS: locs[0].CSS}, hint
	}
	return &automation.Target{Any: locs}, hint
}

// isBrittlePositionalCSS returns true for unanchored structural CSS paths like
// "div > div:nth-of-type(3) > div > button:nth-of-type(2)" that contain no stable
// semantic anchor (#id, .class, or [attr]) and rely on positional combinators.
// Such selectors easily mis-click unrelated sibling buttons when DOM state changes.
func isBrittlePositionalCSS(css string) bool {
	s := strings.TrimSpace(css)
	if s == "" {
		return false
	}
	// Stable anchors: #id, [attr=...], or .class
	if strings.ContainsAny(s, "#[.") {
		return false
	}
	return strings.Contains(s, ">") || strings.Contains(s, ":nth-of-type") || strings.Contains(s, ":nth-child")
}

var genericUtilityCSSRe = regexp.MustCompile(`(?i)^([a-z0-9_-]*\.(hidden|hide|sr-only|visually-hidden|d-none|invisible|opacity-0)|input\[type=["']?file["']?\])$`)

// isGenericUtilityCSS returns true for overly broad CSS selectors that rely solely on
// a generic visibility/utility class (e.g. "input.hidden", ".d-none", ".sr-only") or an
// unscoped file input selector ("input[type=\"file\"]"), which frequently match multiple
// unrelated controls on modern web apps.
func isGenericUtilityCSS(css string) bool {
	s := strings.TrimSpace(css)
	if s == "" {
		return false
	}
	return genericUtilityCSSRe.MatchString(s)
}

// probeCSSMatchCounts evaluates document.querySelectorAll(css).length for each CSS candidate
// in a single CDP EvalInContext round-trip. Best-effort: returns nil on error or empty input.
func probeCSSMatchCounts(ctx context.Context, client *cdp.Client, ctxID int64, locs []automation.Locator) map[string]int {
	if client == nil || len(locs) == 0 {
		return nil
	}
	var selectors []string
	seen := make(map[string]bool)
	for _, loc := range locs {
		s := strings.TrimSpace(loc.CSS)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		selectors = append(selectors, s)
	}
	if len(selectors) == 0 {
		return nil
	}
	selJSON, err := json.Marshal(selectors)
	if err != nil {
		return nil
	}
	js := fmt.Sprintf(`(() => {
		const sels = %s;
		const out = {};
		for (const s of sels) {
			try { out[s] = document.querySelectorAll(s).length; }
			catch (_) { out[s] = -1; }
		}
		return out;
	})()`, string(selJSON))
	raw, err := client.EvalInContext(ctx, ctxID, js)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var counts map[string]int
	if err := json.Unmarshal(raw, &counts); err != nil {
		return nil
	}
	return counts
}

// prioritizeRecordedLocators orders recorded locator candidates from highest semantic
// precision to lowest, and drops brittle unanchored positional CSS whenever a reliable
// semantic locator (stable CSS, AX, XPath, or exact Text) is already present so replay
// will never silently fall through and mis-click an unrelated sibling button.
func prioritizeRecordedLocators(locs []automation.Locator) []automation.Locator {
	return prioritizeRecordedLocatorsWithCounts(locs, nil)
}

// prioritizeRecordedLocatorsWithCounts ranks candidates using optional in-page CSS match counts:
// unique stable CSS (count == 1) > semantic (AX/XPath/exact Text) & unprobed stable CSS >
// ambiguous CSS (count > 1) > loose Text > brittle positional CSS (fallback only) > Coords.
// Generic utility CSS selectors (like "input.hidden") that match multiple elements (count > 1)
// are dropped whenever at least one unique stable CSS or semantic locator is available.
func prioritizeRecordedLocatorsWithCounts(locs []automation.Locator, cssCounts map[string]int) []automation.Locator {
	if len(locs) <= 1 {
		return locs
	}
	var uniqueCSS, stableCSS, ambiguousCSS, ambiguousGenericCSS, semantic, looseText, brittleCSS, coords []automation.Locator
	for _, loc := range locs {
		switch {
		case loc.CSS != "":
			if isBrittlePositionalCSS(loc.CSS) {
				brittleCSS = append(brittleCSS, loc)
				continue
			}
			cnt, probed := 0, false
			if cssCounts != nil {
				cnt, probed = cssCounts[strings.TrimSpace(loc.CSS)]
			}
			if probed && cnt == 1 {
				if isGenericUtilityCSS(loc.CSS) {
					stableCSS = append(stableCSS, loc)
				} else {
					uniqueCSS = append(uniqueCSS, loc)
				}
			} else if probed && cnt > 1 {
				if isGenericUtilityCSS(loc.CSS) {
					ambiguousGenericCSS = append(ambiguousGenericCSS, loc)
				} else {
					ambiguousCSS = append(ambiguousCSS, loc)
				}
			} else {
				if isGenericUtilityCSS(loc.CSS) {
					ambiguousGenericCSS = append(ambiguousGenericCSS, loc)
				} else {
					stableCSS = append(stableCSS, loc)
				}
			}
		case loc.AX != nil || loc.XPath != "" || (loc.Text != "" && loc.Exact):
			semantic = append(semantic, loc)
		case loc.Text != "":
			looseText = append(looseText, loc)
		case loc.Coords != nil:
			coords = append(coords, loc)
		default:
			semantic = append(semantic, loc)
		}
	}

	out := make([]automation.Locator, 0, len(locs))
	out = append(out, uniqueCSS...)
	out = append(out, stableCSS...)
	hasStableCSS := len(uniqueCSS)+len(stableCSS) > 0
	for _, loc := range semantic {
		// When a stable CSS locator is already present for a text input control,
		// drop AX locators with role textbox/searchbox/combobox because their Name
		// often captures the element's live value rather than a stable label.
		if hasStableCSS && loc.AX != nil {
			r := strings.ToLower(strings.TrimSpace(loc.AX.Role))
			if r == "textbox" || r == "searchbox" || r == "combobox" {
				continue
			}
		}
		out = append(out, loc)
	}
	out = append(out, ambiguousCSS...)
	// Only retain ambiguous/generic utility CSS (e.g. "input.hidden") if no stronger locator exists.
	if len(out) == 0 {
		out = append(out, ambiguousGenericCSS...)
	}
	out = append(out, looseText...)
	// Only keep brittle positional CSS when no semantic/anchored locator exists (e.g. icon-only buttons).
	if len(out) == 0 {
		out = append(out, brittleCSS...)
	}
	out = append(out, coords...)
	return out
}
