package automation

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"
)

// Internal structured control-flow signals (propagated up the Go call stack, never leaked as raw errors).
type breakSignal struct{}

func (breakSignal) Error() string { return "break" }

type continueSignal struct{}

func (continueSignal) Error() string { return "continue" }

type returnSignal struct {
	status  RunStatus
	outputs map[string]any
	message string
}

func (r *returnSignal) Error() string { return "return" }

type haltSignal struct {
	status RunStatus
	guard  *GuardResult
	msg    string
}

func (h *haltSignal) Error() string { return h.msg }

// Engine executes declarative automation templates using a Store and OpHandler Registry.
type Engine struct {
	Store    *Store
	Registry *Registry
}

// NewEngine creates an Engine with default Registry if reg is nil.
func NewEngine(store *Store, reg *Registry) *Engine {
	if reg == nil {
		reg = DefaultRegistry()
	}
	return &Engine{
		Store:    store,
		Registry: reg,
	}
}

// StepProgressFunc receives live per-step execution updates during Engine.Run.
type StepProgressFunc func(stepIndex, totalSteps int, trace StepTrace)

type stepProgressCtxKey struct{}

// WithStepProgress attaches an optional live step progress callback to ctx.
func WithStepProgress(ctx context.Context, fn StepProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, stepProgressCtxKey{}, fn)
}

func stepProgressFromContext(ctx context.Context) StepProgressFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(stepProgressCtxKey{}).(StepProgressFunc)
	return fn
}

// Runtime holds mutable per-execution state for one template invocation.
type Runtime struct {
	Engine          *Engine
	Driver          Driver
	Effective       *EffectiveTemplate
	RC              *RunContext
	CallDepth       int
	inGuardRecovery bool
	guardTriggers   map[string]int
	recoveredGuards []string
	trace           []StepTrace
	lastMatchedLoc  string
}

// Run loads domain/action from Store, validates inputs, applies domain guards/defaults, and executes.
func (e *Engine) Run(ctx context.Context, drv Driver, domain, action string, rawInputs map[string]any) RunResult {
	start := time.Now()
	res := RunResult{
		Domain: domain,
		Action: action,
	}
	if e.Store == nil {
		res.Status = StatusFailed
		res.Error = "automation template store is not initialized"
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}
	eff, err := e.Store.ResolveEffective(domain, action)
	if err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}
	return e.RunEffective(ctx, drv, eff, rawInputs)
}

// RunEffective executes a pre-resolved EffectiveTemplate (also convenient for in-memory tests).
func (e *Engine) RunEffective(ctx context.Context, drv Driver, eff *EffectiveTemplate, rawInputs map[string]any) RunResult {
	start := time.Now()
	tmpl := eff.Template
	res := RunResult{
		Domain:     tmpl.Domain,
		Action:     tmpl.Action,
		TemplateID: tmpl.ID,
	}

	boundInputs, err := ValidateAndBindInputs(tmpl.Inputs, rawInputs)
	if err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	rt := &Runtime{
		Engine:        e,
		Driver:        drv,
		Effective:     eff,
		RC:            NewRunContext(tmpl.Domain, tmpl.Action, boundInputs),
		guardTriggers: make(map[string]int),
	}

	if eff.Defaults.DialogPolicy != nil {
		drv.SetDialogPolicy(*eff.Defaults.DialogPolicy)
	}

	// Hook: before_run
	if _, gErr := rt.evaluateGuards(ctx, HookBeforeRun, ""); gErr != nil {
		return rt.finalize(ctx, res, gErr, "", start)
	}

	// Execute top-level steps
	execErr := rt.executeSteps(ctx, tmpl.Steps, "")

	// Hook: after_run (only if main steps completed normally without signal/error)
	if execErr == nil {
		if _, gErr := rt.evaluateGuards(ctx, HookAfterRun, ""); gErr != nil {
			execErr = gErr
		}
	}

	return rt.finalize(ctx, res, execErr, "", start)
}

func (rt *Runtime) finalize(ctx context.Context, res RunResult, err error, failedStepID string, start time.Time) RunResult {
	res.Trace = rt.trace
	res.RecoveredGuards = rt.recoveredGuards
	res.DurationMs = time.Since(start).Milliseconds()

	if err == nil {
		res.Status = StatusSucceeded
		res.Success = true
		res.Outputs = rt.buildOutputs(rt.Effective.Template.Outputs)
		return res
	}

	var retSig *returnSignal
	if errors.As(err, &retSig) {
		st := retSig.status
		if st == "" {
			st = StatusSucceeded
		}
		res.Status = st
		res.Success = st == StatusSucceeded
		res.Message = retSig.message
		if retSig.outputs != nil {
			res.Outputs = retSig.outputs
		} else if res.Success {
			res.Outputs = rt.buildOutputs(rt.Effective.Template.Outputs)
		}
		if st == StatusHumanAssist {
			res.RequiresHumanAssist = true
			res.Diagnostics = rt.captureDiagnostics(ctx, true)
		} else if st == StatusAgentAssist {
			res.RequiresAgentAssist = true
			res.Diagnostics = rt.captureDiagnostics(ctx, true)
		}
		return res
	}

	var halt *haltSignal
	if errors.As(err, &halt) {
		res.Status = halt.status
		res.Success = false
		res.Guard = halt.guard
		res.Message = halt.msg
		res.Error = halt.msg
		if halt.guard != nil && halt.guard.StepID != "" {
			res.FailedStepID = halt.guard.StepID
		}
		if halt.status == StatusHumanAssist {
			res.RequiresHumanAssist = true
			res.Diagnostics = rt.captureDiagnostics(ctx, true)
		} else if halt.status == StatusAgentAssist {
			res.RequiresAgentAssist = true
			res.Diagnostics = rt.captureDiagnostics(ctx, true)
		} else {
			res.Diagnostics = rt.captureDiagnostics(ctx, rt.shouldCaptureOnFailure())
		}
		return res
	}

	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		res.Status = StatusCancelled
		res.Success = false
		res.Error = err.Error()
		res.Diagnostics = rt.captureDiagnostics(ctx, false)
		return res
	}

	var stepErr *stepFailureError
	if errors.As(err, &stepErr) {
		res.FailedStepID = stepErr.stepID
		res.Error = stepErr.Error()
	} else {
		res.FailedStepID = failedStepID
		res.Error = err.Error()
	}
	res.Status = StatusFailed
	res.Success = false
	res.Diagnostics = rt.captureDiagnostics(ctx, rt.shouldCaptureOnFailure())
	return res
}

type stepFailureError struct {
	stepID string
	op     string
	cause  error
}

func (e *stepFailureError) Error() string {
	return fmt.Sprintf("step %q (%s) failed: %v", e.stepID, e.op, e.cause)
}

func (e *stepFailureError) Unwrap() error { return e.cause }

func (rt *Runtime) shouldCaptureOnFailure() bool {
	if rt.Effective.Defaults.CaptureOnFailure == nil {
		return true
	}
	return *rt.Effective.Defaults.CaptureOnFailure
}

func (rt *Runtime) captureDiagnostics(ctx context.Context, includeScreenshot bool) *Diagnostics {
	if rt.Driver == nil {
		return nil
	}
	diagCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ctx

	d := &Diagnostics{
		ActiveTabCount: rt.Driver.TabCount(),
	}
	if u, err := rt.Driver.CurrentURL(diagCtx); err == nil {
		d.CurrentURL = u
	}
	if title, err := rt.Driver.PageTitle(diagCtx); err == nil {
		d.PageTitle = title
	}
	if includeScreenshot {
		if shot, err := rt.Driver.Screenshot(diagCtx, false); err == nil {
			bounded := boundDiagnosticScreenshot(shot)
			d.ScreenshotBase64 = bounded.base64
			d.ScreenshotMIMEType = bounded.mimeType
			d.ScreenshotOmittedReason = bounded.omittedReason
		}
	}
	if ax, err := rt.Driver.AXTreeSnippet(diagCtx, 1500); err == nil {
		d.AXTreeSnippet = ax
	}
	return d
}

func (rt *Runtime) buildOutputs(spec map[string]any) map[string]any {
	if len(spec) == 0 {
		if len(rt.RC.Vars) == 0 {
			return nil
		}
		out := make(map[string]any, len(rt.RC.Vars))
		for k, v := range rt.RC.Vars {
			out[k] = v
		}
		return out
	}
	out := make(map[string]any, len(spec))
	for k, v := range spec {
		out[k] = rt.RC.InterpolateAny(v)
	}
	return out
}

func (rt *Runtime) stepPath(prefix, stepID string) string {
	if prefix == "" {
		return stepID
	}
	return prefix + "." + stepID
}

func (rt *Runtime) executeSteps(ctx context.Context, steps []Step, pathPrefix string) error {
	progressFn := stepProgressFromContext(ctx)
	for i := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		step := &steps[i]
		prevLen := len(rt.trace)
		err := rt.executeSingleStep(ctx, step, pathPrefix)
		if pathPrefix == "" && progressFn != nil && len(rt.trace) > prevLen {
			progressFn(i+1, len(steps), rt.trace[len(rt.trace)-1])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func isControlSignal(err error) bool {
	if err == nil {
		return false
	}
	var b breakSignal
	var c continueSignal
	var r *returnSignal
	var h *haltSignal
	return errors.As(err, &b) || errors.As(err, &c) || errors.As(err, &r) || errors.As(err, &h)
}

func (rt *Runtime) executeSingleStep(ctx context.Context, step *Step, pathPrefix string) error {
	stepStart := time.Now()
	fullPath := rt.stepPath(pathPrefix, step.ID)

	handler, ok := rt.Engine.Registry.Get(step.Op)
	if !ok {
		err := &stepFailureError{stepID: step.ID, op: step.Op, cause: fmt.Errorf("unknown op %q", step.Op)}
		rt.trace = append(rt.trace, StepTrace{
			Path: fullPath, StepID: step.ID, Op: step.Op, Status: "failed",
			DurationMs: time.Since(stepStart).Milliseconds(), Error: err.Error(),
		})
		return err
	}

	// Step-level precondition ("when"): skip cleanly if false
	if step.When != nil && !step.When.IsEmpty() {
		shouldRun, condErr := EvaluateCondition(ctx, rt, step.When)
		if condErr != nil {
			return &stepFailureError{stepID: step.ID, op: step.Op, cause: fmt.Errorf("evaluate step.when: %w", condErr)}
		}
		if !shouldRun {
			rt.trace = append(rt.trace, StepTrace{
				Path: fullPath, StepID: step.ID, Op: step.Op, Status: "skipped",
				DurationMs: time.Since(stepStart).Milliseconds(),
			})
			return nil
		}
	}

	// Guard Hook: before_action (for interactive steps, unless skip_guards)
	if !step.SkipGuards && handler.IsInteractive() {
		outcome, gErr := rt.evaluateGuards(ctx, HookBeforeAction, step.ID)
		if outcome == guardHalted {
			rt.trace = append(rt.trace, StepTrace{
				Path: fullPath, StepID: step.ID, Op: step.Op, Status: "guard_halted",
				DurationMs: time.Since(stepStart).Milliseconds(), Error: gErr.Error(),
			})
			return gErr
		}
	}

	retry := rt.effectiveRetry(step)
	maxAttempts := retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}

	var lastErr error
	attempts := 0
	recoveredOnErr := false

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attempts = attempt
		rt.lastMatchedLoc = ""
		err := handler.Execute(ctx, rt, step, step.With)
		if err == nil {
			lastErr = nil
			break
		}
		if isControlSignal(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		lastErr = err

		// Guard Hook: on_error (diagnose login/modal immediately before blind retries)
		if !step.SkipGuards {
			outcome, gErr := rt.evaluateGuards(ctx, HookOnError, step.ID)
			if outcome == guardHalted {
				rt.trace = append(rt.trace, StepTrace{
					Path: fullPath, StepID: step.ID, Op: step.Op, Status: "guard_halted",
					Attempts: attempts, DurationMs: time.Since(stepStart).Milliseconds(), Error: gErr.Error(),
				})
				return gErr
			}
			if outcome == guardRecovered {
				recoveredOnErr = true
				// Retry once immediately after guard recovery
				rt.lastMatchedLoc = ""
				if retryErr := handler.Execute(ctx, rt, step, step.With); retryErr == nil {
					lastErr = nil
					break
				} else if isControlSignal(retryErr) {
					return retryErr
				} else {
					lastErr = retryErr
				}
			}
		}

		if attempt < maxAttempts {
			backoff := retry.BackoffMs
			if backoff <= 0 {
				backoff = 300
			}
			delay := time.Duration(backoff) * time.Millisecond
			if retry.JitterMs > 0 {
				delay += time.Duration(rand.Intn(retry.JitterMs)) * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
	}

	if lastErr != nil {
		if strings.EqualFold(strings.TrimSpace(step.OnError), "continue") {
			rt.trace = append(rt.trace, StepTrace{
				Path: fullPath, StepID: step.ID, Op: step.Op, Status: "skipped",
				Attempts: attempts, DurationMs: time.Since(stepStart).Milliseconds(), Error: lastErr.Error(),
			})
			return nil
		}
		rt.trace = append(rt.trace, StepTrace{
			Path: fullPath, StepID: step.ID, Op: step.Op, Status: "failed",
			Attempts: attempts, DurationMs: time.Since(stepStart).Milliseconds(), Error: lastErr.Error(),
		})
		return &stepFailureError{stepID: step.ID, op: step.Op, cause: lastErr}
	}

	status := "ok"
	if recoveredOnErr {
		status = "recovered"
	}
	rt.trace = append(rt.trace, StepTrace{
		Path:           fullPath,
		StepID:         step.ID,
		Op:             step.Op,
		Status:         status,
		Attempts:       attempts,
		MatchedLocator: rt.lastMatchedLoc,
		DurationMs:     time.Since(stepStart).Milliseconds(),
	})

	// Post-step Guard Hooks
	if !step.SkipGuards {
		if step.Op == "navigate" || step.Op == "reload" || step.Op == "go_back" || step.Op == "go_forward" {
			if outcome, gErr := rt.evaluateGuards(ctx, HookAfterNavigate, step.ID); outcome == guardHalted {
				return gErr
			}
		}
		if handler.IsInteractive() {
			if outcome, gErr := rt.evaluateGuards(ctx, HookAfterAction, step.ID); outcome == guardHalted {
				return gErr
			}
		}
	}

	return nil
}

func (rt *Runtime) effectiveRetry(step *Step) RetryPolicy {
	if step.Retry != nil {
		return *step.Retry
	}
	// Do not auto-retry structural control-flow blocks unless explicitly requested on the step
	switch step.Op {
	case "if", "switch", "while", "for_each", "try", "call", "break", "continue", "return", "human_assist", "set_var":
		return RetryPolicy{MaxAttempts: 1}
	}
	if rt.Effective.Defaults.Retry != nil {
		return *rt.Effective.Defaults.Retry
	}
	return RetryPolicy{MaxAttempts: 1}
}

func (rt *Runtime) effectiveTimeout(step *Step) time.Duration {
	ms := step.TimeoutMs
	if ms <= 0 {
		ms = rt.Effective.Defaults.StepTimeoutMs
	}
	if ms <= 0 {
		ms = DefaultStepTimeoutMs
	}
	if ms > HardMaxStepTimeoutMs {
		ms = HardMaxStepTimeoutMs
	}
	return time.Duration(ms) * time.Millisecond
}

// ResolveTarget expands a Target's named locator reference and interpolates all dynamic expressions.
func (rt *Runtime) ResolveTarget(t *Target) ([]Locator, string, error) {
	if t == nil || t.IsEmpty() {
		return nil, "", fmt.Errorf("target is empty")
	}
	frame := rt.RC.InterpolateString(t.Frame)
	var rawLocs []Locator

	if t.Ref != "" {
		refName := rt.RC.InterpolateString(t.Ref)
		refTarget, ok := rt.Effective.Locators[refName]
		if !ok {
			return nil, "", fmt.Errorf("locator ref %q not found in template or domain locators", refName)
		}
		if frame == "" {
			frame = rt.RC.InterpolateString(refTarget.Frame)
		}
		rawLocs = append(rawLocs, refTarget.InlineLocators()...)
	}
	rawLocs = append(rawLocs, t.InlineLocators()...)
	if len(rawLocs) == 0 {
		return nil, "", fmt.Errorf("target resolved to zero locators")
	}

	resolved := make([]Locator, len(rawLocs))
	for i, loc := range rawLocs {
		r := Locator{
			CSS:    rt.RC.InterpolateString(loc.CSS),
			Text:   rt.RC.InterpolateString(loc.Text),
			XPath:  rt.RC.InterpolateString(loc.XPath),
			Exact:  loc.Exact,
			Nth:    loc.Nth,
			Pierce: loc.Pierce,
		}
		if loc.AX != nil {
			r.AX = &AXLocator{
				Role:  rt.RC.InterpolateString(loc.AX.Role),
				Name:  rt.RC.InterpolateString(loc.AX.Name),
				Exact: loc.AX.Exact,
			}
		}
		if loc.Coords != nil {
			cp := *loc.Coords
			r.Coords = &cp
		}
		resolved[i] = r
	}
	return resolved, frame, nil
}

// withAutoWaitTarget polls until any locator in target satisfies readyState (e.g. "visible" or "attached")
// within timeout, then invokes fn on the matched locator (falling back to subsequent locators on error).
func (rt *Runtime) withAutoWaitTarget(
	ctx context.Context,
	step *Step,
	target *Target,
	readyState string,
	fn func(loc Locator, frame string) error,
) error {
	locs, frame, err := rt.ResolveTarget(target)
	if err != nil {
		return err
	}
	timeout := rt.effectiveTimeout(step)
	deadline := time.Now().Add(timeout)

	var lastErr error
	for {
		triedReady := false
		// Pass through candidate locators in fallback order
		for _, loc := range locs {
			// Coords locators have no DOM readiness check; execute directly
			if loc.Coords == nil && readyState != "" {
				ok, checkErr := rt.Driver.CheckLocatorState(ctx, loc, frame, readyState)
				if checkErr != nil {
					lastErr = checkErr
					continue
				}
				if !ok {
					lastErr = fmt.Errorf("target (%s) not %s", describeLocator(loc), readyState)
					continue
				}
			}
			triedReady = true
			if execErr := fn(loc, frame); execErr == nil {
				rt.lastMatchedLoc = describeLocator(loc)
				return nil
			} else {
				lastErr = execErr
			}
		}

		// If at least one locator was ready but execution itself failed, return immediately
		// so executeSingleStep can trigger HookOnError guards and RetryPolicy cleanly.
		if triedReady || time.Now().After(deadline) {
			if lastErr == nil {
				lastErr = fmt.Errorf("target not ready within %v", timeout)
			}
			return lastErr
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(DefaultWaitPollMs * time.Millisecond):
		}
	}
}

func describeLocator(loc Locator) string {
	switch {
	case loc.CSS != "":
		return "css:" + loc.CSS
	case loc.AX != nil:
		return fmt.Sprintf("ax:%s:%s", loc.AX.Role, loc.AX.Name)
	case loc.Text != "":
		return "text:" + loc.Text
	case loc.XPath != "":
		return "xpath:" + loc.XPath
	case loc.Coords != nil:
		return fmt.Sprintf("coords:%.0f,%.0f", loc.Coords.X, loc.Coords.Y)
	default:
		return "unknown"
	}
}

func (rt *Runtime) callSubTemplate(ctx context.Context, domain, action string, inputs map[string]any) (map[string]any, error) {
	if rt.CallDepth >= DefaultMaxCallDepth {
		return nil, fmt.Errorf("call template depth limit (%d) exceeded calling %s/%s", DefaultMaxCallDepth, domain, action)
	}
	if rt.Engine.Store == nil {
		return nil, fmt.Errorf("cannot call template %s/%s: store not initialized", domain, action)
	}
	eff, err := rt.Engine.Store.ResolveEffective(domain, action)
	if err != nil {
		return nil, err
	}
	boundInputs, err := ValidateAndBindInputs(eff.Template.Inputs, inputs)
	if err != nil {
		return nil, fmt.Errorf("sub-template %s/%s inputs: %w", domain, action, err)
	}
	child := &Runtime{
		Engine:          rt.Engine,
		Driver:          rt.Driver,
		Effective:       eff,
		RC:              NewRunContext(eff.Template.Domain, eff.Template.Action, boundInputs),
		CallDepth:       rt.CallDepth + 1,
		inGuardRecovery: rt.inGuardRecovery,
		guardTriggers:   make(map[string]int),
	}
	execErr := child.executeSteps(ctx, eff.Template.Steps, fmt.Sprintf("call[%s/%s]", domain, action))
	rt.trace = append(rt.trace, child.trace...)
	rt.recoveredGuards = append(rt.recoveredGuards, child.recoveredGuards...)

	var retSig *returnSignal
	if errors.As(execErr, &retSig) {
		if retSig.status != "" && retSig.status != StatusSucceeded {
			return nil, retSig
		}
		if retSig.outputs != nil {
			return retSig.outputs, nil
		}
		return child.buildOutputs(eff.Template.Outputs), nil
	}
	if execErr != nil {
		return nil, execErr
	}
	return child.buildOutputs(eff.Template.Outputs), nil
}
