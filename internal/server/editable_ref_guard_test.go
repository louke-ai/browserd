package server

import (
	"strings"
	"testing"

	"browserd/internal/domprune"
	"browserd/internal/session"
)

func TestValidateEditableRefTargetAX(t *testing.T) {
	sess := &session.Session{
		LastPruned: &domprune.PruneResult{
			RefMap: map[int]*domprune.PrunedNode{
				4: {Role: "button", Name: "切换旧版编辑器"},
				5: {Role: "link", Name: "草稿箱"},
				6: {Role: "textbox", Name: "请输入标题"},
				7: {Role: "generic", Name: ""},
			},
		},
	}

	if err := validateEditableRefTarget(sess, 4, "type"); err == nil || !strings.Contains(err.Error(), "non-editable") {
		t.Fatalf("expected button ref [4] rejected for type, got: %v", err)
	}
	if err := validateEditableRefTarget(sess, 5, "paste"); err == nil || !strings.Contains(err.Error(), "non-editable") {
		t.Fatalf("expected link ref [5] rejected for paste, got: %v", err)
	}
	if err := validateEditableRefTarget(sess, 6, "type"); err != nil {
		t.Fatalf("expected textbox ref [6] allowed, got: %v", err)
	}
	if err := validateEditableRefTarget(sess, 7, "paste"); err != nil {
		t.Fatalf("expected generic editor ref [7] allowed, got: %v", err)
	}
}
