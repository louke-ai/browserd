package kinematics

import (
	"math"
	"testing"
	"time"
)

func TestCalculateDistance(t *testing.T) {
	p1 := Point{X: 0, Y: 0}
	p2 := Point{X: 300, Y: 400}
	d := CalculateDistance(p1, p2)
	if math.Abs(d-500.0) > 1e-6 {
		t.Fatalf("expected distance 500, got %f", d)
	}
}

func TestCalculateFittsDuration(t *testing.T) {
	dur := CalculateFittsDuration(500, 100, 40)
	if dur < 100*time.Millisecond || dur > 2*time.Second {
		t.Fatalf("fitts duration out of expected bounds: %v", dur)
	}

	shortDur := CalculateFittsDuration(0.5, 50, 50)
	if shortDur > 50*time.Millisecond {
		t.Fatalf("short distance duration too long: %v", shortDur)
	}
}

func TestGenerateHumanTrajectory(t *testing.T) {
	start := Point{X: 100, Y: 100}
	center := Point{X: 600, Y: 500}
	w, h := 80.0, 30.0

	steps := GenerateHumanTrajectory(start, center, w, h)
	if len(steps) < 12 {
		t.Fatalf("expected at least 12 trajectory steps, got %d", len(steps))
	}

	// First point should be near start
	first := steps[0].Point
	if math.Hypot(first.X-start.X, first.Y-start.Y) > 20.0 {
		t.Fatalf("first point too far from start: %+v vs %+v", first, start)
	}

	// Last point should be within target bounds
	last := steps[len(steps)-1].Point
	if math.Abs(last.X-center.X) > w/2.0+10.0 || math.Abs(last.Y-center.Y) > h/2.0+10.0 {
		t.Fatalf("destination out of target bounds: %+v vs center %+v, w=%f, h=%f", last, center, w, h)
	}

	// All step delays should be positive and reasonable
	for i, s := range steps {
		if s.Delay <= 0 || s.Delay > 500*time.Millisecond {
			t.Fatalf("step %d delay abnormal: %v", i, s.Delay)
		}
	}
}

func TestGenerateTypingSequence(t *testing.T) {
	text := "Hello World!"
	events := GenerateTypingSequence(text, false)

	// Each character emits rawKeyDown + char + keyUp = 3 events
	expectedCount := len([]rune(text)) * 3
	if len(events) != expectedCount {
		t.Fatalf("expected %d events, got %d", expectedCount, len(events))
	}

	// Test with typos enabled
	typoText := "The quick brown fox jumps over the lazy dog"
	typoEvents := GenerateTypingSequence(typoText, true)
	if len(typoEvents) < len([]rune(typoText))*3 {
		t.Fatalf("expected at least %d events with typos, got %d", len([]rune(typoText))*3, len(typoEvents))
	}
}