package kinematics

import (
	"math"
	"math/rand"
	"time"
)

// CalculateDistance computes the Euclidean distance between two points.
func CalculateDistance(p1, p2 Point) float64 {
	return math.Hypot(p2.X-p1.X, p2.Y-p1.Y)
}

// CalculateFittsDuration calculates human movement time using the Shannon formulation of Fitts's Law:
// MT = a + b * log2(2 * D / W)
// Typical human constants: a ≈ 80ms, b ≈ 110ms.
func CalculateFittsDuration(distance, targetW, targetH float64) time.Duration {
	effectiveW := math.Min(targetW, targetH)
	if effectiveW <= 0 {
		effectiveW = 24.0
	}
	if distance < 1.0 {
		return 15 * time.Millisecond
	}
	id := math.Log2((2.0 * distance) / effectiveW)
	if id < 0 {
		id = 0
	}
	// Add natural variance (±15%)
	durationMs := (80.0 + 110.0*id) * (0.85 + rand.Float64()*0.3)
	return time.Duration(durationMs * float64(time.Millisecond))
}

// ApplyJitter introduces subtle human motor noise to a coordinate.
func ApplyJitter(p Point, amplitude float64) Point {
	return Point{
		X: p.X + rand.NormFloat64()*amplitude,
		Y: p.Y + rand.NormFloat64()*amplitude,
	}
}