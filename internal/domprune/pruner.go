package domprune

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"browserd/internal/cdp"
)

// InteractiveRoles define elements that a user or agent can interact with or rely on for key navigation.
var InteractiveRoles = map[string]bool{
	"button":           true,
	"link":             true,
	"searchbox":        true,
	"textbox":          true,
	"combobox":         true,
	"checkbox":         true,
	"radio":            true,
	"tab":              true,
	"menuitem":         true,
	"menuitemcheckbox": true,
	"menuitemradio":    true,
	"switch":           true,
	"slider":           true,
	"spinbutton":       true,
	"heading":          true,
	"dialog":           true,
	"alert":            true,
	"alertdialog":      true,
	"option":           true,
	"listbox":          true,
	"treeitem":         true,
	"status":           true,
	"progressbar":      true,
}

// PruneResult holds the pruned nodes, reference index map, and compact text view.
type PruneResult struct {
	SnapshotID      string              `json:"snapshot_id,omitempty"`
	Digest          string              `json:"digest,omitempty"`
	Nodes           []*PrunedNode       `json:"nodes"`
	FormattedText   string              `json:"formatted_text"`
	RefMap          map[int]*PrunedNode `json:"-"`
	EstimatedTokens int                 `json:"estimated_tokens"`
}

// RoleSoftQuota limits repetitive navigation/toolbar/choice roles during pass 1 so high-signal form
// inputs, status alerts, and bottom action buttons are not starved out of the node budget.
var roleSoftQuota = map[string]int{
	"link":             20,
	"button":           45,
	"radio":            10,
	"menuitem":         12,
	"menuitemcheckbox": 10,
	"menuitemradio":    10,
	"option":           15,
	"tab":              10,
}

const (
	maxPrunedNodes         = 120
	buttonHeadQuota        = 25
	buttonTailQuota        = 20
	maxStandardNameRunes   = 60
	maxStatusAlertRunes    = 120
)

// PruneAXTree filters raw AXTree nodes into a compact interactive list (<800 tokens).
func PruneAXTree(rawNodes []cdp.AXNode) *PruneResult {
	type candidate struct {
		origIdx int
		node    *PrunedNode
	}

	candidates := make([]candidate, 0, len(rawNodes)/4)
	for _, n := range rawNodes {
		if n.Ignored {
			continue
		}

		role := ""
		if n.Role != nil {
			role = strings.ToLower(n.Role.GetStringValue())
		}
		if !InteractiveRoles[role] {
			continue
		}

		name := ""
		if n.Name != nil {
			name = strings.TrimSpace(n.Name.GetStringValue())
		}
		desc := ""
		if n.Description != nil {
			desc = strings.TrimSpace(n.Description.GetStringValue())
		}
		val := ""
		if n.Value != nil {
			val = strings.TrimSpace(n.Value.GetStringValue())
		}

		// Skip empty interactive elements with no name, value or children description unless it is an input
		if name == "" && val == "" && desc == "" && role != "textbox" && role != "searchbox" {
			continue
		}

		// Truncate overly verbose text safely by runes to protect UTF-8 and Token budget.
		// Allow longer text for alert/alertdialog/status so validation/toast messages stay intact.
		maxNameRunes := maxStandardNameRunes
		if role == "alert" || role == "alertdialog" || role == "status" {
			maxNameRunes = maxStatusAlertRunes
		}
		if runes := []rune(name); len(runes) > maxNameRunes {
			name = string(runes[:maxNameRunes-3]) + "..."
		}
		if runes := []rune(val); len(runes) > 40 {
			val = string(runes[:37]) + "..."
		}

		disabled := false
		focused := false
		checked := ""
		selectedFlag := false
		expanded := ""
		required := false
		invalid := false
		placeholder := ""
		for _, prop := range n.Properties {
			strVal := strings.ToLower(strings.TrimSpace(prop.Value.GetStringValue()))
			boolTrue := strVal == "true" || prop.Value.Value == true
			boolFalse := strVal == "false" || prop.Value.Value == false
			switch prop.Name {
			case "disabled":
				if boolTrue {
					disabled = true
				}
			case "focused":
				if boolTrue {
					focused = true
				}
			case "checked":
				switch {
				case boolTrue:
					checked = "true"
				case boolFalse:
					checked = "false"
				case strVal == "mixed":
					checked = "mixed"
				}
			case "selected":
				if boolTrue {
					selectedFlag = true
				}
			case "expanded":
				switch {
				case boolTrue:
					expanded = "true"
				case boolFalse:
					expanded = "false"
				}
			case "required":
				if boolTrue {
					required = true
				}
			case "invalid":
				if boolTrue || strVal == "grammar" || strVal == "spelling" {
					invalid = true
				}
			case "placeholder":
				if p := strings.TrimSpace(prop.Value.GetStringValue()); p != "" {
					placeholder = p
				}
			}
		}
		if placeholder == "" && name == "" && desc != "" {
			placeholder = desc
		}
		if runes := []rune(placeholder); len(runes) > 50 {
			placeholder = string(runes[:47]) + "..."
		}

		candidates = append(candidates, candidate{
			origIdx: len(candidates),
			node: &PrunedNode{
				Role:          role,
				Name:          name,
				Value:         val,
				Description:   desc,
				BackendNodeID: n.BackendDOMNodeID,
				Checked:       checked,
				Selected:      selectedFlag,
				Expanded:      expanded,
				Required:      required,
				Invalid:       invalid,
				Disabled:      disabled,
				Focused:       focused,
			},
		})
	}

	// Select up to maxPrunedNodes using priority-aware balanced quotas:
	// 1. Pre-select head+tail buttons when button count exceeds roleSoftQuota["button"]
	//    so top rich-text toolbars never starve bottom form submit/save buttons.
	// 2. Select all non-capped roles (inputs, checkboxes, alerts, status) + other roles up to quota.
	// 3. Backfill any remaining slots in DOM order.
	selected := make([]bool, len(candidates))
	picked := 0
	var overflow []int

	var buttonIdxs []int
	for i, c := range candidates {
		if c.node.Role == "button" {
			buttonIdxs = append(buttonIdxs, i)
		}
	}
	buttonAllowed := make(map[int]bool, len(buttonIdxs))
	btnQuota := roleSoftQuota["button"]
	if len(buttonIdxs) <= btnQuota {
		for _, idx := range buttonIdxs {
			buttonAllowed[idx] = true
		}
	} else {
		head := buttonHeadQuota
		tail := buttonTailQuota
		if head+tail > btnQuota {
			head = btnQuota / 2
			tail = btnQuota - head
		}
		for _, idx := range buttonIdxs[:head] {
			buttonAllowed[idx] = true
		}
		for _, idx := range buttonIdxs[len(buttonIdxs)-tail:] {
			buttonAllowed[idx] = true
		}
	}

	// Pass 1a: Reserve high-priority form inputs, checkboxes, switches, dialogs, alerts, and status messages first.
	for i, c := range candidates {
		if picked >= maxPrunedNodes {
			break
		}
		if _, hasQuota := roleSoftQuota[c.node.Role]; !hasQuota {
			selected[i] = true
			picked++
		}
	}

	// Pass 1b: Fill quota-managed roles (using head+tail split for buttons).
	roleCount := make(map[string]int)
	for i, c := range candidates {
		if selected[i] {
			continue
		}
		if c.node.Role == "button" {
			if buttonAllowed[i] && picked < maxPrunedNodes {
				selected[i] = true
				picked++
			} else {
				overflow = append(overflow, i)
			}
			continue
		}
		quota := roleSoftQuota[c.node.Role]
		if roleCount[c.node.Role] >= quota || picked >= maxPrunedNodes {
			overflow = append(overflow, i)
			continue
		}
		roleCount[c.node.Role]++
		selected[i] = true
		picked++
	}

	// Pass 2: Backfill any remaining slots in original DOM order.
	for _, idx := range overflow {
		if picked >= maxPrunedNodes {
			break
		}
		selected[idx] = true
		picked++
	}

	pruned := make([]*PrunedNode, 0, picked)
	refMap := make(map[int]*PrunedNode, picked)
	var sb strings.Builder

	refIdx := 1
	for i, c := range candidates {
		if !selected[i] {
			continue
		}
		node := c.node
		node.RefIndex = refIdx
		pruned = append(pruned, node)
		refMap[refIdx] = node

		// Format line: [1] <button> "Publish Article" (focused)
		var line strings.Builder
		line.WriteString(fmt.Sprintf("[%d] <%s>", refIdx, node.Role))
		if node.Name != "" {
			line.WriteString(fmt.Sprintf(" %q", node.Name))
		} else if node.Description != "" {
			desc := node.Description
			if runes := []rune(desc); len(runes) > 50 {
				desc = string(runes[:47]) + "..."
			}
			line.WriteString(fmt.Sprintf(" placeholder=%q", desc))
		}
		if node.Value != "" {
			line.WriteString(fmt.Sprintf(" value=%q", node.Value))
		}
		switch node.Checked {
		case "true":
			line.WriteString(" (checked)")
		case "false":
			line.WriteString(" (unchecked)")
		case "mixed":
			line.WriteString(" (mixed)")
		}
		if node.Selected {
			line.WriteString(" (selected)")
		}
		switch node.Expanded {
		case "true":
			line.WriteString(" (expanded)")
		case "false":
			line.WriteString(" (collapsed)")
		}
		if node.Required {
			line.WriteString(" (required)")
		}
		if node.Invalid {
			line.WriteString(" (invalid)")
		}
		if node.Disabled {
			line.WriteString(" (disabled)")
		}
		if node.Focused {
			line.WriteString(" (focused)")
		}
		line.WriteString("\n")

		sb.WriteString(line.String())
		refIdx++
	}

	if omitted := len(candidates) - len(pruned); omitted > 0 {
		sb.WriteString(fmt.Sprintf("... and %d more elements omitted to respect token budget.\n", omitted))
	}

	formatted := sb.String()
	// Approx estimation: 1 token ≈ 4 characters
	tokens := len(formatted) / 4
	if tokens < 1 && len(formatted) > 0 {
		tokens = 1
	}

	return &PruneResult{
		Digest:          ComputeTextDigest(formatted),
		Nodes:           pruned,
		FormattedText:   formatted,
		RefMap:          refMap,
		EstimatedTokens: tokens,
	}
}

// ComputeTextDigest returns a short deterministic SHA-256 hex digest (12 chars) for snapshot change detection.
func ComputeTextDigest(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

func nodeIdentityKey(n *PrunedNode) string {
	return n.Role + "|" + n.Name + "|" + n.Description
}

func nodeStateSummary(n *PrunedNode) string {
	var parts []string
	if n.Value != "" {
		parts = append(parts, "value="+n.Value)
	}
	if n.Checked != "" {
		parts = append(parts, "checked="+n.Checked)
	}
	if n.Selected {
		parts = append(parts, "selected")
	}
	if n.Expanded != "" {
		parts = append(parts, "expanded="+n.Expanded)
	}
	if n.Disabled {
		parts = append(parts, "disabled")
	}
	if n.Invalid {
		parts = append(parts, "invalid")
	}
	return strings.Join(parts, ",")
}

func formatCompactDiffNode(prefix string, n *PrunedNode) string {
	label := fmt.Sprintf("%s [%d] <%s>", prefix, n.RefIndex, n.Role)
	if n.Name != "" {
		label += fmt.Sprintf(" %q", n.Name)
	} else if n.Description != "" {
		label += fmt.Sprintf(" placeholder=%q", n.Description)
	}
	if st := nodeStateSummary(n); st != "" {
		label += " (" + st + ")"
	}
	return label
}

// ComputeAXDiff produces a concise, domain-agnostic diff summary (up to 20 lines) between
// two pruned AXTree snapshots so the Agent can immediately spot newly opened dialogs,
// validation alerts, enabled buttons, or updated form values.
func ComputeAXDiff(prev, curr *PruneResult) string {
	if prev == nil || curr == nil {
		return ""
	}
	if prev.Digest != "" && prev.Digest == curr.Digest {
		return ""
	}
	prevMap := make(map[string]*PrunedNode, len(prev.Nodes))
	for _, n := range prev.Nodes {
		prevMap[nodeIdentityKey(n)] = n
	}
	currMap := make(map[string]*PrunedNode, len(curr.Nodes))
	for _, n := range curr.Nodes {
		currMap[nodeIdentityKey(n)] = n
	}

	const maxLines = 20
	var lines []string
	// 1. Newly appeared or state-changed elements (most actionable for next step).
	for _, n := range curr.Nodes {
		if len(lines) >= maxLines {
			break
		}
		k := nodeIdentityKey(n)
		old, existed := prevMap[k]
		if !existed {
			lines = append(lines, formatCompactDiffNode("+", n))
			continue
		}
		if nodeStateSummary(old) != nodeStateSummary(n) {
			lines = append(lines, formatCompactDiffNode("~", n))
		}
	}
	// 2. Disappeared elements (useful when confirming a modal/toast closed).
	for _, n := range prev.Nodes {
		if len(lines) >= maxLines {
			break
		}
		k := nodeIdentityKey(n)
		if _, stillThere := currMap[k]; !stillThere {
			lines = append(lines, fmt.Sprintf("- <%s> %q", n.Role, n.Name))
		}
	}
	return strings.Join(lines, "\n")
}