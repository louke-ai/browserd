package kinematics

import (
	"math"
	"math/rand"
	"time"
)

type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type TrajectoryStep struct {
	Point Point         `json:"point"`
	Delay time.Duration `json:"delay"`
}

// GenerateHumanTrajectory produces a smooth, human-like mouse movement trajectory
// utilizing Fitts's Law, two-phase cubic Bézier curves, overshoot with correction,
// and physiological tremor (micro-jitter).
func GenerateHumanTrajectory(start Point, targetCenter Point, targetW, targetH float64) []TrajectoryStep {
	if targetW <= 0 {
		targetW = 24.0
	}
	if targetH <= 0 {
		targetH = 24.0
	}

	// 1. Random off-center landing position (2D Gaussian distribution, never clicking exact center)
	targetX := targetCenter.X + rand.NormFloat64()*(targetW/6.0)
	targetY := targetCenter.Y + rand.NormFloat64()*(targetH/6.0)
	targetX = math.Max(targetCenter.X-targetW/2.2, math.Min(targetCenter.X+targetW/2.2, targetX))
	targetY = math.Max(targetCenter.Y-targetH/2.2, math.Min(targetCenter.Y+targetH/2.2, targetY))
	destination := Point{X: targetX, Y: targetY}

	dx := destination.X - start.X
	dy := destination.Y - start.Y
	distance := math.Hypot(dx, dy)
	if distance < 1.0 {
		return []TrajectoryStep{{Point: destination, Delay: 10 * time.Millisecond}}
	}

	// 2. Fitts's Law estimated movement time: MT = a + b * log2(2D/W)
	effectiveW := math.Min(targetW, targetH)
	if effectiveW <= 0 {
		effectiveW = 24.0
	}
	id := math.Log2((2.0 * distance) / effectiveW)
	if id < 0 {
		id = 0
	}
	totalDurationMs := (80.0 + 110.0*id) * (0.85 + rand.Float64()*0.3)

	// 3. Overshoot determination (long distances > 150px have ~65% probability to overshoot 5-15px)
	hasOvershoot := distance > 150.0 && rand.Float64() < 0.65
	var overshootPoint Point
	if hasOvershoot {
		ratio := 1.0 + (5.0+rand.Float64()*10.0)/distance
		overshootPoint = Point{
			X: start.X + dx*ratio + (rand.Float64()-0.5)*8.0,
			Y: start.Y + dy*ratio + (rand.Float64()-0.5)*8.0,
		}
	}

	// Step count based on distance (approx 60 Hz sampling rate)
	numSteps := int(math.Max(12.0, math.Min(80.0, totalDurationMs/16.0)))
	steps := make([]TrajectoryStep, 0, numSteps+8)

	// Phase 1: Ballistic phase towards (overshootPoint or destination)
	p0 := start
	phase1End := destination
	if hasOvershoot {
		phase1End = overshootPoint
	}

	// Control points for Cubic Bézier curve
	// Human hand typically arcs slightly to one side based on forearm biomechanics
	normalX := -dy / distance
	normalY := dx / distance
	curvature := (rand.Float64() - 0.45) * math.Min(80.0, distance*0.3)

	p1 := Point{
		X: start.X + dx*0.25 + normalX*curvature,
		Y: start.Y + dy*0.25 + normalY*curvature,
	}
	p2 := Point{
		X: start.X + dx*0.75 + normalX*(curvature*0.7),
		Y: start.Y + dy*0.75 + normalY*(curvature*0.7),
	}

	for i := 1; i <= numSteps; i++ {
		t := float64(i) / float64(numSteps)
		// Biological velocity profile: bell-shaped acceleration/deceleration (smoothstep or beta-like)
		easedT := t * t * (3.0 - 2.0*t)

		pt := evaluateCubicBezier(p0, p1, p2, phase1End, easedT)

		// Add physiological tremor / micro-jitter (amplitude 0.3 - 0.8px)
		if i < numSteps {
			pt.X += (rand.Float64() - 0.5) * 0.8
			pt.Y += (rand.Float64() - 0.5) * 0.8
		}

		stepDelay := time.Duration(totalDurationMs/float64(numSteps)) * time.Millisecond
		// Random jitter in step arrival timing (12ms - 20ms)
		stepDelay += time.Duration((rand.Float64()-0.5)*6.0) * time.Millisecond
		if stepDelay < 5*time.Millisecond {
			stepDelay = 5 * time.Millisecond
		}

		steps = append(steps, TrajectoryStep{Point: pt, Delay: stepDelay})
	}

	// Phase 2: Corrective phase if overshot
	if hasOvershoot {
		correctiveSteps := 4 + rand.Intn(4)
		for j := 1; j <= correctiveSteps; j++ {
			t := float64(j) / float64(correctiveSteps)
			easedT := t * t * (3.0 - 2.0*t)
			cx := overshootPoint.X + (destination.X-overshootPoint.X)*easedT
			cy := overshootPoint.Y + (destination.Y-overshootPoint.Y)*easedT
			if j < correctiveSteps {
				cx += (rand.Float64() - 0.5) * 0.5
				cy += (rand.Float64() - 0.5) * 0.5
			}
			steps = append(steps, TrajectoryStep{
				Point: Point{X: cx, Y: cy},
				Delay: time.Duration(12+rand.Intn(8)) * time.Millisecond,
			})
		}
	}

	return steps
}

func evaluateCubicBezier(p0, p1, p2, p3 Point, t float64) Point {
	u := 1.0 - t
	tt := t * t
	uu := u * u
	uuu := uu * u
	ttt := tt * t

	x := uuu*p0.X + 3.0*uu*t*p1.X + 3.0*u*tt*p2.X + ttt*p3.X
	y := uuu*p0.Y + 3.0*uu*t*p1.Y + 3.0*u*tt*p2.Y + ttt*p3.Y
	return Point{X: x, Y: y}
}