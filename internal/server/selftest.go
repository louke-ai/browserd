package server

import (
	"fmt"
	"net/http"
	"time"

	"browserd/internal/cdp"
	"browserd/internal/domprune"
	"browserd/internal/kinematics"
)

const (
	ToolName    = "lok-browser"
	ToolVersion = "2.0.0"
)

// OfflineSelfTestResult is shared by the CLI and HTTP test entry points.
type OfflineSelfTestResult struct {
	Ref        string `json:"ref"`
	Success    bool   `json:"success"`
	Message    string `json:"message"`
	DurationNS int64  `json:"duration_ns"`
	ExecutedAt string `json:"executed_at"`
}

// RunOfflineSelfTest runs core checks using only in-memory test data.
func RunOfflineSelfTest() OfflineSelfTestResult {
	start := time.Now()
	failure := offlineSelfTestFailure()
	result := OfflineSelfTestResult{
		Ref:        ToolName + "@" + ToolVersion,
		Success:    failure == "",
		Message:    failure,
		DurationNS: time.Since(start).Nanoseconds(),
		ExecutedAt: time.Now().Format(time.RFC3339),
	}
	if result.Success {
		result.Message = "all offline kinematic and pruner assertions passed"
	}
	return result
}

func offlineSelfTestFailure() string {
	dur := kinematics.CalculateFittsDuration(500, 100, 40)
	if dur <= 0 {
		return "fitts duration calculation returned non-positive value"
	}

	steps := kinematics.GenerateHumanTrajectory(kinematics.Point{X: 50, Y: 50}, kinematics.Point{X: 400, Y: 300}, 60, 30)
	if len(steps) < 10 {
		return fmt.Sprintf("human trajectory produced too few steps: %d", len(steps))
	}

	typingEvents := kinematics.GenerateTypingSequence("Test Louke 2026", false)
	if len(typingEvents) < 20 {
		return fmt.Sprintf("typing sequence generated too few events: %d", len(typingEvents))
	}

	mockNodes := []cdp.AXNode{
		{NodeID: "1", Role: &cdp.AXValue{Value: "genericContainer"}},
		{NodeID: "2", Role: &cdp.AXValue{Value: "button"}, Name: &cdp.AXValue{Value: "OK"}, BackendDOMNodeID: 101},
	}
	pruneRes := domprune.PruneAXTree(mockNodes)
	if len(pruneRes.Nodes) != 1 || pruneRes.Nodes[0].Name != "OK" {
		return "domprune failed to correctly prune mock AXTree"
	}
	if pruneRes.EstimatedTokens >= 800 {
		return "domprune exceeded strict 800 token budget"
	}
	return ""
}

func (s *Server) handleSelfTest(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, RunOfflineSelfTest())
}
