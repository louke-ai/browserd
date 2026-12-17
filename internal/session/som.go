package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"browserd/internal/domprune"
)

// CaptureVisualMarks scans the active viewport DOM for visible interactive elements
// (including non-ARIA clickable divs/spans/icons with pointer cursors), assigns
// 1-based numeric mark IDs, updates s.LastMarks and sets s.lastRefSource = "som".
func (s *Session) CaptureVisualMarks(ctx context.Context, maxMarks int) ([]domprune.VisualMark, float64, float64, error) {
	if maxMarks <= 0 {
		maxMarks = 80
	}
	if maxMarks > 150 {
		maxMarks = 150
	}

	client, ctxID := s.activeClientAndContext()
	if client == nil {
		return nil, 0, 0, fmt.Errorf("session has no active CDP client")
	}
	s.mu.Lock()
	activeFrame := s.activeFrameLabel
	if activeFrame == "" {
		activeFrame = s.activeFrameID
	}
	s.mu.Unlock()

	expr := fmt.Sprintf(`(() => {
		const maxMarks = %d;
		const vw = window.innerWidth || document.documentElement.clientWidth || 1280;
		const vh = window.innerHeight || document.documentElement.clientHeight || 800;

		const isDynamicID = (id) => {
			if (!id) return true;
			return /^([0-9]+|[a-f0-9]{8,}|.*-[0-9]{4,}|.*_[0-9]{4,}|react-.*|rc-.*|el-id-.*|mui-.*)$/i.test(id);
		};

		const cssEsc = (v) => {
			if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(v);
			return String(v).replace(/["\\]/g, '\\$&');
		};

		const buildSelector = (el) => {
			for (const attr of ['data-testid', 'data-test', 'data-cy']) {
				const v = el.getAttribute(attr);
				if (v) return '[' + attr + '="' + v.replace(/"/g, '\\"') + '"]';
			}
			if (el.id && !isDynamicID(el.id) && !/[\s:.#\[\]]/.test(el.id)) {
				return '#' + cssEsc(el.id);
			}
			const tag = el.tagName.toLowerCase();
			const name = el.getAttribute('name');
			if (name) return tag + '[name="' + name.replace(/"/g, '\\"') + '"]';
			const aria = el.getAttribute('aria-label');
			if (aria && aria.length <= 60) return tag + '[aria-label="' + aria.replace(/"/g, '\\"') + '"]';
			const ph = el.getAttribute('placeholder');
			if (ph && ph.length <= 60) return tag + '[placeholder="' + ph.replace(/"/g, '\\"') + '"]';

			// Build short unique structural path
			const parts = [];
			let cur = el;
			for (let depth = 0; cur && cur.nodeType === 1 && depth < 5; depth++) {
				const t = cur.tagName.toLowerCase();
				if (cur.id && !isDynamicID(cur.id) && !/[\s:.#\[\]]/.test(cur.id)) {
					parts.unshift('#' + cssEsc(cur.id));
					break;
				}
				let nth = 1;
				let sib = cur.previousElementSibling;
				while (sib) {
					if (sib.tagName === cur.tagName) nth++;
					sib = sib.previousElementSibling;
				}
				const parent = cur.parentElement;
				let sameTagCount = 0;
				if (parent) {
					for (let i = 0; i < parent.children.length; i++) {
						if (parent.children[i].tagName === cur.tagName) sameTagCount++;
					}
				}
				parts.unshift(sameTagCount > 1 ? (t + ':nth-of-type(' + nth + ')') : t);
				cur = parent;
			}
			return parts.join(' > ');
		};

		const interactiveTags = new Set(['a', 'button', 'input', 'textarea', 'select', 'summary', 'option']);
		const interactiveRoles = new Set([
			'button', 'link', 'textbox', 'searchbox', 'combobox', 'listbox',
			'option', 'checkbox', 'radio', 'switch', 'tab', 'menuitem',
			'menuitemcheckbox', 'menuitemradio', 'slider', 'spinbutton', 'treeitem'
		]);

		const collectElements = (root, out) => {
			if (!root) return;
			const list = root.querySelectorAll('*');
			for (let i = 0; i < list.length; i++) {
				const el = list[i];
				out.push(el);
				if (el.shadowRoot) {
					collectElements(el.shadowRoot, out);
				}
			}
		};
		const candidates = [];
		const scanDoc = (doc, offsetX, offsetY, clipL, clipT, clipR, clipB, frameSel) => {
			if (!doc) return;
			const win = doc.defaultView || window;
			// Handle editable iframe body (e.g. TinyMCE / designMode rich-text editors)
			if (frameSel && doc.body && (doc.body.isContentEditable || doc.designMode === 'on')) {
				const bw = clipR - clipL;
				const bh = clipB - clipT;
				if (bw >= 24 && bh >= 24) {
					let txt = (doc.body.innerText || doc.body.textContent || '').replace(/\s+/g, ' ').trim();
					if (txt.length > 50) txt = txt.slice(0, 49) + '…';
					candidates.push({
						el: doc.body,
						tag: 'body',
						role: 'textbox',
						text: txt,
						placeholder: '',
						selector: 'body',
						frame: frameSel,
						checked: false,
						disabled: false,
						x: Math.round(clipL * 10) / 10,
						y: Math.round(clipT * 10) / 10,
						w: Math.round(bw * 10) / 10,
						h: Math.round(bh * 10) / 10,
						area: bw * bh
					});
				}
			}
			const nodes = [];
			collectElements(doc, nodes);
			for (let i = 0; i < nodes.length; i++) {
				const el = nodes[i];
				const tag = el.tagName.toLowerCase();
				if (tag === 'html' || tag === 'body' || tag === 'script' || tag === 'style' || tag === 'noscript' || tag === 'meta' || tag === 'link') {
					continue;
				}
				const role = (el.getAttribute('role') || '').toLowerCase().trim();
				const isCE = el.isContentEditable && (!el.parentElement || !el.parentElement.isContentEditable);
				const hasClick = interactiveTags.has(tag) || interactiveRoles.has(role) || isCE ||
					el.hasAttribute('onclick') || el.getAttribute('tabindex') === '0';

				const rect = el.getBoundingClientRect();
				if (rect.width < 6 || rect.height < 6) continue;
				const absL = offsetX + rect.left;
				const absT = offsetY + rect.top;
				const absR = offsetX + rect.right;
				const absB = offsetY + rect.bottom;
				if (absB <= clipT || absT >= clipB || absR <= clipL || absL >= clipR) continue;

				const cs = win.getComputedStyle(el);
				if (cs.display === 'none' || cs.visibility === 'hidden' || parseFloat(cs.opacity || '1') < 0.05) continue;

				let isInteractive = hasClick;
				let effRole = role;
				if (!isInteractive && cs.cursor === 'pointer') {
					if (rect.width <= vw * 0.85 && rect.height <= vh * 0.45) {
						const hasInteractiveChild = el.querySelector('a,button,input,textarea,select,[role="button"],[role="link"]');
						if (!hasInteractiveChild) {
							isInteractive = true;
						}
					}
				}
				// Detect custom text-editor / input containers (e.g. CodeMirror, Monaco, Ace, Quill)
				// whose inner textarea is 1x1 hidden while the outer container has cursor:text.
				if (!isInteractive && cs.cursor === 'text') {
					if (rect.width >= 80 && rect.height >= 24 && rect.width <= vw * 0.98 && rect.height <= vh * 0.92) {
						let hasVisibleEditableChild = false;
						const edChildren = el.querySelectorAll('input,textarea,[contenteditable="true"],[role="textbox"]');
						for (let k = 0; k < edChildren.length; k++) {
							const cr = edChildren[k].getBoundingClientRect();
							if (cr.width >= 20 && cr.height >= 16) {
								hasVisibleEditableChild = true;
								break;
							}
						}
						if (!hasVisibleEditableChild) {
							isInteractive = true;
							if (!effRole) effRole = 'textbox';
						}
					}
				}
				if (!isInteractive) continue;

				const x = Math.max(clipL, absL);
				const y = Math.max(clipT, absT);
				const x2 = Math.min(clipR, absR);
				const y2 = Math.min(clipB, absB);
				const w = x2 - x;
				const h = y2 - y;
				if (w < 6 || h < 6) continue;

				let text = '';
				if (tag === 'input' || tag === 'textarea') {
					text = (el.getAttribute('aria-label') || el.value || '').trim();
				} else {
					text = (el.getAttribute('aria-label') || el.innerText || el.textContent || el.getAttribute('title') || '').replace(/\s+/g, ' ').trim();
				}
				if (text.length > 60) text = text.slice(0, 59) + '…';

				const ph = (el.getAttribute('placeholder') || el.getAttribute('data-placeholder') || el.getAttribute('aria-placeholder') || '').trim();
				const checked = !!(el.checked || el.getAttribute('aria-checked') === 'true' || el.getAttribute('aria-selected') === 'true');
				const disabled = !!(el.disabled || el.getAttribute('aria-disabled') === 'true');
				let inModal = false;
				if (el.closest) {
					if (el.closest('[role="dialog"], [aria-modal="true"], dialog[open]')) {
						inModal = true;
					} else {
						let cur = el.parentElement;
						for (let d = 0; cur && cur !== doc.body && d < 12; d++, cur = cur.parentElement) {
							const cls = typeof cur.className === 'string' ? cur.className : '';
							if (/(?:modal|dialog|drawer)/i.test(cls)) {
								const pcs = window.getComputedStyle(cur);
								if (pcs.position === 'fixed' || (pcs.position !== 'static' && parseInt(pcs.zIndex || '0', 10) >= 10)) {
									inModal = true;
									break;
								}
							}
						}
					}
				}

				candidates.push({
					el,
					tag,
					role: effRole,
					text,
					placeholder: ph,
					selector: buildSelector(el),
					frame: frameSel,
					checked,
					disabled,
					in_modal: inModal,
					x: Math.round(x * 10) / 10,
					y: Math.round(y * 10) / 10,
					w: Math.round(w * 10) / 10,
					h: Math.round(h * 10) / 10,
					area: w * h
				});
			}
		};

		scanDoc(document, 0, 0, 0, 0, vw, vh, '');

		// Also penetrate visible same-origin iframes transparently
		const iframes = document.querySelectorAll('iframe');
		for (let i = 0; i < iframes.length; i++) {
			const fr = iframes[i];
			const frRect = fr.getBoundingClientRect();
			if (frRect.width < 20 || frRect.height < 20) continue;
			if (frRect.bottom <= 0 || frRect.top >= vh || frRect.right <= 0 || frRect.left >= vw) continue;
			const cs = window.getComputedStyle(fr);
			if (cs.display === 'none' || cs.visibility === 'hidden') continue;
			try {
				const fdoc = fr.contentDocument;
				if (!fdoc) continue;
				const fSel = buildSelector(fr);
				scanDoc(
					fdoc,
					frRect.left,
					frRect.top,
					Math.max(0, frRect.left),
					Math.max(0, frRect.top),
					Math.min(vw, frRect.right),
					Math.min(vh, frRect.bottom),
					fSel
				);
			} catch (_) {
				// Cross-origin iframe: skip safely
			}
		}

		// Deduplicate nested overlapping boxes (keep smaller/innermost interactive element when center overlaps)
		const filtered = [];
		for (let i = 0; i < candidates.length; i++) {
			const c = candidates[i];
			let duplicate = false;
			for (let j = 0; j < filtered.length; j++) {
				const f = filtered[j];
				const dx = Math.abs((c.x + c.w/2) - (f.x + f.w/2));
				const dy = Math.abs((c.y + c.h/2) - (f.y + f.h/2));
				if (dx < 6 && dy < 6 && Math.abs(c.w - f.w) < 12 && Math.abs(c.h - f.h) < 12) {
					duplicate = true;
					break;
				}
			}
			if (!duplicate) filtered.push(c);
		}

		// Sort top-to-bottom, left-to-right (visual reading order)
		filtered.sort((a, b) => {
			if (Math.abs(a.y - b.y) > 12) return a.y - b.y;
			return a.x - b.x;
		});

		const sliced = filtered.slice(0, maxMarks);
		const marks = sliced.map((c, idx) => ({
			id: idx + 1,
			tag: c.tag,
			role: c.role,
			text: c.text,
			placeholder: c.placeholder,
			selector: c.selector || buildSelector(c.el),
			frame: c.frame || '',
			checked: c.checked,
			disabled: c.disabled,
			in_modal: !!c.in_modal,
			x: c.x,
			y: c.y,
			w: c.w,
			h: c.h
		}));

		return { viewport_w: vw, viewport_h: vh, marks };
	})()`, maxMarks)

	raw, err := client.EvalInContext(ctx, ctxID, expr)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("capture visual marks eval: %w", err)
	}
	var payload struct {
		ViewportW float64               `json:"viewport_w"`
		ViewportH float64               `json:"viewport_h"`
		Marks     []domprune.VisualMark `json:"marks"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, 0, 0, fmt.Errorf("parse visual marks: %w", err)
	}

	markMap := make(map[int]domprune.VisualMark, len(payload.Marks))
	for i := range payload.Marks {
		if payload.Marks[i].Frame == "" && activeFrame != "" {
			payload.Marks[i].Frame = activeFrame
		}
		markMap[payload.Marks[i].ID] = payload.Marks[i]
	}

	s.mu.Lock()
	s.LastMarks = markMap
	s.lastRefSource = "som"
	s.mu.Unlock()

	return payload.Marks, payload.ViewportW, payload.ViewportH, nil
}

// GetVisualMark returns the cached SoM mark for ref if present.
func (s *Session) GetVisualMark(ref int) (domprune.VisualMark, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastMarks == nil {
		return domprune.VisualMark{}, false
	}
	m, ok := s.LastMarks[ref]
	return m, ok
}

// LastRefSource returns "som" or "ax" indicating which ref table was populated most recently.
func (s *Session) LastRefSource() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(s.lastRefSource) == "" {
		return "ax"
	}
	return s.lastRefSource
}
