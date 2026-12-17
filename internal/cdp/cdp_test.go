package cdp

import (
	"context"
	"math"
	"testing"
)

func TestAntiDetectionArgs(t *testing.T) {
	args := AntiDetectionArgs()
	hasAutomation := false
	for _, a := range args {
		if a == "--disable-blink-features=AutomationControlled" {
			hasAutomation = true
		}
	}
	if !hasAutomation {
		t.Fatalf("expected --disable-blink-features=AutomationControlled in args")
	}
	required := []string{
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
	}
	for _, want := range required {
		found := false
		for _, a := range args {
			if a == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected anti-throttling flag %q in AntiDetectionArgs()", want)
		}
	}
}

func TestQuadToBoundingBox(t *testing.T) {
	quad := []float64{100, 200, 300, 200, 300, 250, 100, 250}
	box := QuadToBoundingBox(quad)

	if math.Abs(box.CenterX-200.0) > 1e-6 {
		t.Fatalf("expected CenterX 200, got %f", box.CenterX)
	}
	if math.Abs(box.CenterY-225.0) > 1e-6 {
		t.Fatalf("expected CenterY 225, got %f", box.CenterY)
	}
	if math.Abs(box.Width-200.0) > 1e-6 {
		t.Fatalf("expected Width 200, got %f", box.Width)
	}
	if math.Abs(box.Height-50.0) > 1e-6 {
		t.Fatalf("expected Height 50, got %f", box.Height)
	}
}

func TestRuntimeEnableForbidden(t *testing.T) {
	client := &Client{}
	err := client.Call(context.Background(), "Runtime.enable", nil, nil)
	if err == nil {
		t.Fatalf("expected error when attempting Runtime.enable, got nil")
	}
}