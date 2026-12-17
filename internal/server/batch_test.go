//go:build !no_rpc

package server

import (
	"encoding/json"
	"strings"
	"testing"

	"browserd/internal/toolrpc"
)

func TestValidateBatchInputEnforcesAllowlistAndBounds(t *testing.T) {
	// Empty steps rejected.
	if err := ValidateBatchInput(BatchInput{}); err == nil {
		t.Fatalf("expected empty batch to fail validation")
	}

	// Valid L0/L1 batch passes.
	valid := BatchInput{
		Speed: "fast",
		Steps: []BatchStepInput{
			{Action: "type", Ref: 1, Text: "hello"},
			{Action: "select_option", Ref: 2, Label: "Option A"},
			{Action: "check", Ref: 3},
			{Action: "click", Ref: 4},
			{Action: "extract", Selector: "h1", As: "heading"},
		},
	}
	if err := ValidateBatchInput(valid); err != nil {
		t.Fatalf("expected valid batch to pass, got: %v", err)
	}

	// L2 submit inside batch MUST be rejected to preserve kernel governance boundary.
	withSubmit := BatchInput{
		Steps: []BatchStepInput{
			{Action: "type", Ref: 1, Text: "title"},
			{Action: "submit", Ref: 2},
		},
	}
	if err := ValidateBatchInput(withSubmit); err == nil || !strings.Contains(err.Error(), "submit") {
		t.Fatalf("expected batch with L2 submit to be rejected, got: %v", err)
	}

	// Exceeding maxBatchSteps rejected.
	tooMany := BatchInput{Steps: make([]BatchStepInput, maxBatchSteps+1)}
	for i := range tooMany.Steps {
		tooMany.Steps[i] = BatchStepInput{Action: "click", Ref: 1}
	}
	if err := ValidateBatchInput(tooMany); err == nil {
		t.Fatalf("expected >%d steps to fail validation", maxBatchSteps)
	}
}

func TestFlexibleStepCountHandlesBothDragDropIntAndBatchArray(t *testing.T) {
	var dragIn BrowserActionInput
	if err := json.Unmarshal([]byte(`{"action":"drag_drop","from_selector":"#a","to_selector":"#b","steps":12}`), &dragIn); err != nil {
		t.Fatalf("unmarshal drag_drop failed: %v", err)
	}
	if int(dragIn.Steps) != 12 {
		t.Fatalf("expected drag_drop steps=12, got %d", dragIn.Steps)
	}

	var batchIn BrowserActionInput
	if err := json.Unmarshal([]byte(`{"action":"batch","speed":"fast","steps":[{"action":"click","ref":1}]}`), &batchIn); err != nil {
		t.Fatalf("unmarshal batch into BrowserActionInput failed: %v", err)
	}
	if batchIn.Action != "batch" {
		t.Fatalf("expected action=batch, got %q", batchIn.Action)
	}
}

func TestBatchActionRegisteredAndDescriptorValid(t *testing.T) {
	srv := NewServer(0, nil, nil).BuildRPCServer()
	desc := srv.Descriptor()
	if err := toolrpc.ValidateDescriptor(desc); err != nil {
		t.Fatalf("ValidateDescriptor failed: %v", err)
	}
	spec, ok := desc.Actions["batch"]
	if !ok {
		t.Fatalf("expected 'batch' action registered in ToolRPC descriptor")
	}
	if spec.Risk != "L1" {
		t.Fatalf("expected batch risk L1, got %q", spec.Risk)
	}
	for _, act := range []string{"navigate", "click", "type", "paste", "select_option", "check", "submit"} {
		aSpec, exists := desc.Actions[act]
		if !exists {
			t.Fatalf("missing action %q", act)
		}
		if !strings.Contains(string(aSpec.InputSchema), `"include_snapshot"`) {
			t.Fatalf("expected action %q InputSchema to expose include_snapshot", act)
		}
	}
}
