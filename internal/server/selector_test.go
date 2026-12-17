//go:build !no_rpc

package server

import (
	"encoding/json"
	"testing"

	"browserd/internal/toolrpc"
)

func TestParseSelectorLocator(t *testing.T) {
	cases := []struct {
		raw       string
		wantStrat string
		wantVal   string
		wantExact bool
	}{
		{raw: "#submit_btn", wantStrat: "css", wantVal: "#submit_btn"},
		{raw: "css=button.primary", wantStrat: "css", wantVal: "button.primary"},
		{raw: "text=存为草稿", wantStrat: "text", wantVal: "存为草稿", wantExact: false},
		{raw: "text==存为草稿", wantStrat: "text", wantVal: "存为草稿", wantExact: true},
		{raw: "xpath=//button[text()='发布']", wantStrat: "xpath", wantVal: "//button[text()='发布']"},
		{raw: "//button[normalize-space(.)='存为草稿']", wantStrat: "xpath", wantVal: "//button[normalize-space(.)='存为草稿']"},
		{raw: "(//button)[1]", wantStrat: "xpath", wantVal: "(//button)[1]"},
	}
	for _, tc := range cases {
		loc := parseSelectorLocator(tc.raw)
		if loc.Strategy() != tc.wantStrat {
			t.Fatalf("%q: got strategy %q, want %q", tc.raw, loc.Strategy(), tc.wantStrat)
		}
		gotVal := selectorDisplay(loc)
		if gotVal != tc.wantVal {
			t.Fatalf("%q: got value %q, want %q", tc.raw, gotVal, tc.wantVal)
		}
		if loc.Exact != tc.wantExact {
			t.Fatalf("%q: got exact=%v, want %v", tc.raw, loc.Exact, tc.wantExact)
		}
	}
}

func TestRPCv1DescriptorSupportsRefAcrossDOMActions(t *testing.T) {
	srv := &Server{}
	rpcSrv := srv.BuildRPCServer()
	desc := rpcSrv.Descriptor()
	if err := toolrpc.ValidateDescriptor(desc); err != nil {
		t.Fatalf("ValidateDescriptor failed: %v", err)
	}

	domActions := []string{"click", "hover", "type", "select_option", "check", "wait_for_selector", "assert", "extract", "upload_file", "submit", "scroll"}
	for _, act := range domActions {
		spec, ok := desc.Actions[act]
		if !ok {
			t.Fatalf("missing action %q", act)
		}
		var schema map[string]any
		if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
			t.Fatalf("%s invalid InputSchema JSON: %v", act, err)
		}
		if reqRaw, hasReq := schema["required"]; hasReq {
			t.Fatalf("%s should not require selector unconditionally when ref is supported, got required=%v", act, reqRaw)
		}
		props, _ := schema["properties"].(map[string]any)
		if _, hasRef := props["ref"]; !hasRef {
			t.Fatalf("%s missing 'ref' property in InputSchema", act)
		}
	}
}
