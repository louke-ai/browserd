package domprune

import (
	"strings"
	"testing"

	"browserd/internal/cdp"
)

func TestComputeAXDiffDetectsAddedChangedAndRemovedNodes(t *testing.T) {
	strVal := func(s string) *cdp.AXValue { return &cdp.AXValue{Type: "string", Value: s} }

	prev := PruneAXTree([]cdp.AXNode{
		{Role: strVal("textbox"), Name: strVal("Email"), Value: strVal(""), BackendDOMNodeID: 1},
		{Role: strVal("button"), Name: strVal("Next"), BackendDOMNodeID: 2},
		{Role: strVal("dialog"), Name: strVal("Old Banner"), BackendDOMNodeID: 3},
	})
	curr := PruneAXTree([]cdp.AXNode{
		{Role: strVal("textbox"), Name: strVal("Email"), Value: strVal("alice@example.com"), BackendDOMNodeID: 1},
		{Role: strVal("button"), Name: strVal("Next"), BackendDOMNodeID: 2},
		{Role: strVal("alert"), Name: strVal("Verification code sent"), BackendDOMNodeID: 4},
	})

	if prev.Digest == "" || curr.Digest == "" || prev.Digest == curr.Digest {
		t.Fatalf("expected distinct non-empty digests: prev=%q curr=%q", prev.Digest, curr.Digest)
	}
	diff := ComputeAXDiff(prev, curr)
	if !strings.Contains(diff, `~ [1] <textbox> "Email" (value=alice@example.com)`) {
		t.Fatalf("expected changed textbox value in diff, got:\n%s", diff)
	}
	if !strings.Contains(diff, `+ [3] <alert> "Verification code sent"`) {
		t.Fatalf("expected added alert in diff, got:\n%s", diff)
	}
	if !strings.Contains(diff, `- <dialog> "Old Banner"`) {
		t.Fatalf("expected removed dialog in diff, got:\n%s", diff)
	}

	// Identical snapshot produces empty diff.
	if sameDiff := ComputeAXDiff(curr, curr); sameDiff != "" {
		t.Fatalf("expected empty diff for identical snapshots, got: %q", sameDiff)
	}
}
