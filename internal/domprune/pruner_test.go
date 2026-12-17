package domprune

import (
	"fmt"
	"strings"
	"testing"

	"browserd/internal/cdp"
)

func TestPruneAXTree(t *testing.T) {
	rawNodes := []cdp.AXNode{
		{
			NodeID:  "1",
			Ignored: false,
			Role:    &cdp.AXValue{Value: "genericContainer"},
		},
		{
			NodeID:           "2",
			Ignored:          false,
			Role:             &cdp.AXValue{Value: "searchbox"},
			Name:             &cdp.AXValue{Value: "Search here..."},
			BackendDOMNodeID: 101,
		},
		{
			NodeID:  "3",
			Ignored: true, // Should be omitted
			Role:    &cdp.AXValue{Value: "button"},
			Name:    &cdp.AXValue{Value: "Hidden Button"},
		},
		{
			NodeID:           "4",
			Ignored:          false,
			Role:             &cdp.AXValue{Value: "button"},
			Name:             &cdp.AXValue{Value: "Publish Article"},
			BackendDOMNodeID: 102,
			Properties: []cdp.AXProperty{
				{Name: "focused", Value: cdp.AXValue{Value: "true"}},
			},
		},
		{
			NodeID:           "5",
			Ignored:          false,
			Role:             &cdp.AXValue{Value: "textbox"},
			Name:             &cdp.AXValue{Value: "Title"},
			Value:            &cdp.AXValue{Value: "Draft 1"},
			BackendDOMNodeID: 103,
			Properties: []cdp.AXProperty{
				{Name: "disabled", Value: cdp.AXValue{Value: "true"}},
			},
		},
	}

	result := PruneAXTree(rawNodes)
	if len(result.Nodes) != 3 {
		t.Fatalf("expected 3 interactive nodes, got %d", len(result.Nodes))
	}

	if result.Nodes[0].RefIndex != 1 || result.Nodes[0].Role != "searchbox" {
		t.Fatalf("first node mismatch: %+v", result.Nodes[0])
	}
	if result.Nodes[1].RefIndex != 2 || !result.Nodes[1].Focused {
		t.Fatalf("second node should be focused: %+v", result.Nodes[1])
	}
	if result.Nodes[2].RefIndex != 3 || !result.Nodes[2].Disabled || result.Nodes[2].Value != "Draft 1" {
		t.Fatalf("third node mismatch: %+v", result.Nodes[2])
	}

	if !strings.Contains(result.FormattedText, `[1] <searchbox> "Search here..."`) {
		t.Fatalf("formatted text missing searchbox: %s", result.FormattedText)
	}
	if !strings.Contains(result.FormattedText, `[2] <button> "Publish Article" (focused)`) {
		t.Fatalf("formatted text missing button: %s", result.FormattedText)
	}
	if !strings.Contains(result.FormattedText, `[3] <textbox> "Title" value="Draft 1" (disabled)`) {
		t.Fatalf("formatted text missing textbox: %s", result.FormattedText)
	}

	if result.EstimatedTokens <= 0 || result.EstimatedTokens >= 800 {
		t.Fatalf("estimated tokens %d out of expected range (0, 800)", result.EstimatedTokens)
	}
}

func TestPruneAXTreeHeavyPageBudget(t *testing.T) {
	// Generate 300 interactive nodes to simulate a heavy portal homepage
	rawNodes := make([]cdp.AXNode, 0, 300)
	for i := 1; i <= 300; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID:           fmt.Sprintf("node-%d", i),
			BackendDOMNodeID: int64(i),
			Role:             &cdp.AXValue{Value: "button"},
			Name:             &cdp.AXValue{Value: fmt.Sprintf("Navigation Link Action Button Item %d", i)},
		})
	}

	result := PruneAXTree(rawNodes)
	if len(result.Nodes) > maxPrunedNodes {
		t.Fatalf("expected capped node count <= %d, got %d", maxPrunedNodes, len(result.Nodes))
	}
	if result.EstimatedTokens >= 2500 {
		t.Fatalf("expected <2500 estimated tokens, got %d", result.EstimatedTokens)
	}
	t.Logf("Heavy page estimated tokens: %d (nodes=%d)", result.EstimatedTokens, len(result.Nodes))
}

func TestPruneAXTreeQuotaPreservesTailButtons(t *testing.T) {
	var rawNodes []cdp.AXNode
	for i := 1; i <= 25; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID:           fmt.Sprintf("link-%d", i),
			BackendDOMNodeID: int64(i),
			Role:             &cdp.AXValue{Value: "link"},
			Name:             &cdp.AXValue{Value: fmt.Sprintf("Nav %d", i)},
		})
	}
	for i := 1; i <= 60; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID:           fmt.Sprintf("radio-%d", i),
			BackendDOMNodeID: int64(100 + i),
			Role:             &cdp.AXValue{Value: "radio"},
			Name:             &cdp.AXValue{Value: fmt.Sprintf("Category %d", i)},
		})
	}
	rawNodes = append(rawNodes,
		cdp.AXNode{
			NodeID:           "btn-save",
			BackendDOMNodeID: 901,
			Role:             &cdp.AXValue{Value: "button"},
			Name:             &cdp.AXValue{Value: "存为草稿"},
		},
		cdp.AXNode{
			NodeID:           "btn-pub",
			BackendDOMNodeID: 902,
			Role:             &cdp.AXValue{Value: "button"},
			Name:             &cdp.AXValue{Value: "发布"},
		},
	)

	result := PruneAXTree(rawNodes)
	if len(result.Nodes) > maxPrunedNodes {
		t.Fatalf("expected <= %d nodes, got %d", maxPrunedNodes, len(result.Nodes))
	}
	if !strings.Contains(result.FormattedText, `"存为草稿"`) || !strings.Contains(result.FormattedText, `"发布"`) {
		t.Fatalf("expected tail buttons preserved despite noisy links/radios, got:\n%s", result.FormattedText)
	}
}

func TestPruneAXTreeHeadTailButtonBalancingPreservesBottomSubmit(t *testing.T) {
	var rawNodes []cdp.AXNode
	// Simulate 70 top toolbar buttons + 30 navbar links + 25 radios before bottom submit buttons
	for i := 1; i <= 30; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID: fmt.Sprintf("l-%d", i), BackendDOMNodeID: int64(i),
			Role: &cdp.AXValue{Value: "link"}, Name: &cdp.AXValue{Value: fmt.Sprintf("Nav %d", i)},
		})
	}
	for i := 1; i <= 70; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID: fmt.Sprintf("tb-%d", i), BackendDOMNodeID: int64(100 + i),
			Role: &cdp.AXValue{Value: "button"}, Name: &cdp.AXValue{Value: fmt.Sprintf("Toolbar %d", i)},
		})
	}
	for i := 1; i <= 25; i++ {
		rawNodes = append(rawNodes, cdp.AXNode{
			NodeID: fmt.Sprintf("opt-%d", i), BackendDOMNodeID: int64(200 + i),
			Role: &cdp.AXValue{Value: "option"}, Name: &cdp.AXValue{Value: fmt.Sprintf("Option %d", i)},
		})
	}
	rawNodes = append(rawNodes,
		cdp.AXNode{NodeID: "save", BackendDOMNodeID: 991, Role: &cdp.AXValue{Value: "button"}, Name: &cdp.AXValue{Value: "Save Draft"}},
		cdp.AXNode{NodeID: "submit", BackendDOMNodeID: 992, Role: &cdp.AXValue{Value: "button"}, Name: &cdp.AXValue{Value: "Submit Form"}},
	)

	res := PruneAXTree(rawNodes)
	if len(res.Nodes) > maxPrunedNodes {
		t.Fatalf("expected <= %d nodes, got %d", maxPrunedNodes, len(res.Nodes))
	}
	if !strings.Contains(res.FormattedText, `"Save Draft"`) || !strings.Contains(res.FormattedText, `"Submit Form"`) {
		t.Fatalf("expected bottom action buttons preserved via head+tail button balancing, got:\n%s", res.FormattedText)
	}
	if !strings.Contains(res.FormattedText, `"Toolbar 1"`) {
		t.Fatalf("expected top toolbar buttons retained in head slice, got:\n%s", res.FormattedText)
	}
	if !strings.Contains(res.FormattedText, "more elements omitted") {
		t.Fatalf("expected omission notice when candidates > %d", maxPrunedNodes)
	}
}

func TestPruneAXTreeStatesAndExtendedRoles(t *testing.T) {
	longStatus := "Validation error: an entry with the exact same title already exists in your workspace, please choose a unique title."
	rawNodes := []cdp.AXNode{
		{
			NodeID: "cb1", BackendDOMNodeID: 1,
			Role: &cdp.AXValue{Value: "checkbox"}, Name: &cdp.AXValue{Value: "Publish Now"},
			Properties: []cdp.AXProperty{{Name: "checked", Value: cdp.AXValue{Value: "true"}}},
		},
		{
			NodeID: "cb2", BackendDOMNodeID: 2,
			Role: &cdp.AXValue{Value: "checkbox"}, Name: &cdp.AXValue{Value: "Allow Comments"},
			Properties: []cdp.AXProperty{{Name: "checked", Value: cdp.AXValue{Value: "false"}}},
		},
		{
			NodeID: "dd1", BackendDOMNodeID: 3,
			Role: &cdp.AXValue{Value: "combobox"}, Name: &cdp.AXValue{Value: "Editor Mode"},
			Properties: []cdp.AXProperty{
				{Name: "expanded", Value: cdp.AXValue{Value: "true"}},
				{Name: "required", Value: cdp.AXValue{Value: "true"}},
			},
		},
		{
			NodeID: "opt1", BackendDOMNodeID: 4,
			Role: &cdp.AXValue{Value: "option"}, Name: &cdp.AXValue{Value: "Markdown"},
			Properties: []cdp.AXProperty{{Name: "selected", Value: cdp.AXValue{Value: "true"}}},
		},
		{
			NodeID: "st1", BackendDOMNodeID: 5,
			Role: &cdp.AXValue{Value: "status"}, Name: &cdp.AXValue{Value: longStatus},
		},
	}

	res := PruneAXTree(rawNodes)
	if len(res.Nodes) != 5 {
		t.Fatalf("expected all 5 nodes kept, got %d:\n%s", len(res.Nodes), res.FormattedText)
	}
	for _, want := range []string{
		`<checkbox> "Publish Now" (checked)`,
		`<checkbox> "Allow Comments" (unchecked)`,
		`<combobox> "Editor Mode" (expanded) (required)`,
		`<option> "Markdown" (selected)`,
		`<status> "` + longStatus + `"`,
	} {
		if !strings.Contains(res.FormattedText, want) {
			t.Fatalf("expected %q in formatted output, got:\n%s", want, res.FormattedText)
		}
	}
}