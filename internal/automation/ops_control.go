package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func registerControlOps(r *Registry) {
	r.Register(&ifOp{})
	r.Register(&switchOp{})
	r.Register(&whileOp{})
	r.Register(&forEachOp{})
	r.Register(&tryOp{})
	r.Register(&callOp{})
	r.Register(&breakOp{})
	r.Register(&continueOp{})
	r.Register(&returnOp{})
	r.Register(&humanAssistOp{})
}

// --- if ---

type ifParams struct {
	Condition ConditionExpr `json:"condition"`
	Then      []Step        `json:"then"`
	Else      []Step        `json:"else,omitempty"`
}

type ifOp struct{}

func (*ifOp) Name() string        { return "if" }
func (*ifOp) IsInteractive() bool { return false }
func (*ifOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p ifParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateCondition(&p.Condition, vctx); err != nil {
		return err
	}
	if len(p.Then) == 0 && len(p.Else) == 0 {
		return fmt.Errorf("if requires non-empty then or else steps")
	}
	if err := validateSteps(p.Then, vctx); err != nil {
		return fmt.Errorf("then: %w", err)
	}
	if err := validateSteps(p.Else, vctx); err != nil {
		return fmt.Errorf("else: %w", err)
	}
	return nil
}
func (*ifOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p ifParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	ok, err := EvaluateCondition(ctx, rt, &p.Condition)
	if err != nil {
		return err
	}
	if ok {
		return rt.executeSteps(ctx, p.Then, step.ID+".then")
	}
	if len(p.Else) > 0 {
		return rt.executeSteps(ctx, p.Else, step.ID+".else")
	}
	return nil
}

// --- switch ---

type switchCase struct {
	Condition ConditionExpr `json:"condition"`
	Steps     []Step        `json:"steps"`
}

type switchParams struct {
	Cases   []switchCase `json:"cases"`
	Default []Step       `json:"default,omitempty"`
}

type switchOp struct{}

func (*switchOp) Name() string        { return "switch" }
func (*switchOp) IsInteractive() bool { return false }
func (*switchOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p switchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if len(p.Cases) == 0 {
		return fmt.Errorf("switch requires at least one case")
	}
	for i, c := range p.Cases {
		if err := validateCondition(&c.Condition, vctx); err != nil {
			return fmt.Errorf("cases[%d].condition: %w", i, err)
		}
		if err := validateSteps(c.Steps, vctx); err != nil {
			return fmt.Errorf("cases[%d].steps: %w", i, err)
		}
	}
	if len(p.Default) > 0 {
		if err := validateSteps(p.Default, vctx); err != nil {
			return fmt.Errorf("default: %w", err)
		}
	}
	return nil
}
func (*switchOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p switchParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	for i := range p.Cases {
		ok, err := EvaluateCondition(ctx, rt, &p.Cases[i].Condition)
		if err != nil {
			return err
		}
		if ok {
			return rt.executeSteps(ctx, p.Cases[i].Steps, fmt.Sprintf("%s.case[%d]", step.ID, i))
		}
	}
	if len(p.Default) > 0 {
		return rt.executeSteps(ctx, p.Default, step.ID+".default")
	}
	return nil
}

// --- while ---

type whileParams struct {
	Condition     ConditionExpr `json:"condition"`
	MaxIterations int           `json:"max_iterations,omitempty"`
	Steps         []Step        `json:"steps"`
}

type whileOp struct{}

func (*whileOp) Name() string        { return "while" }
func (*whileOp) IsInteractive() bool { return false }
func (*whileOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p whileParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if err := validateCondition(&p.Condition, vctx); err != nil {
		return err
	}
	if p.MaxIterations < 0 || p.MaxIterations > HardMaxIterations {
		return fmt.Errorf("while max_iterations %d out of range [0,%d]", p.MaxIterations, HardMaxIterations)
	}
	if len(p.Steps) == 0 {
		return fmt.Errorf("while requires non-empty steps")
	}
	childCtx := *vctx
	childCtx.InsideLoop = true
	return validateSteps(p.Steps, &childCtx)
}
func (*whileOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p whileParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	maxIter := p.MaxIterations
	if maxIter <= 0 {
		maxIter = DefaultMaxIterations
	}
	if maxIter > HardMaxIterations {
		maxIter = HardMaxIterations
	}

	for i := 0; i < maxIter; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := EvaluateCondition(ctx, rt, &p.Condition)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		rt.RC.PushLoop(LoopFrame{Index: i})
		stepErr := rt.executeSteps(ctx, p.Steps, fmt.Sprintf("%s[%d]", step.ID, i))
		rt.RC.PopLoop()

		if stepErr == nil {
			continue
		}
		var brk breakSignal
		if errors.As(stepErr, &brk) {
			break
		}
		var cont continueSignal
		if errors.As(stepErr, &cont) {
			continue
		}
		return stepErr
	}
	return nil
}

// --- for_each ---

type forEachParams struct {
	Items         any    `json:"items"` // Expression string like "{{vars.list}}" or inline JSON array
	ItemVar       string `json:"item_var,omitempty"`
	IndexVar      string `json:"index_var,omitempty"`
	MaxIterations int    `json:"max_iterations,omitempty"`
	Steps         []Step `json:"steps"`
}

type forEachOp struct{}

func (*forEachOp) Name() string        { return "for_each" }
func (*forEachOp) IsInteractive() bool { return false }
func (*forEachOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p forEachParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if p.Items == nil {
		return fmt.Errorf("for_each requires items")
	}
	if p.MaxIterations < 0 || p.MaxIterations > HardMaxIterations {
		return fmt.Errorf("for_each max_iterations %d out of range [0,%d]", p.MaxIterations, HardMaxIterations)
	}
	if len(p.Steps) == 0 {
		return fmt.Errorf("for_each requires non-empty steps")
	}
	childCtx := *vctx
	childCtx.InsideLoop = true
	return validateSteps(p.Steps, &childCtx)
}
func (*forEachOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p forEachParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	resolved := rt.RC.InterpolateAny(p.Items)
	items := toSlice(resolved)
	maxIter := p.MaxIterations
	if maxIter <= 0 {
		maxIter = HardMaxIterations
	}
	if maxIter > HardMaxIterations {
		maxIter = HardMaxIterations
	}
	if len(items) > maxIter {
		items = items[:maxIter]
	}

	for i, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		rt.RC.PushLoop(LoopFrame{
			Index:    i,
			Item:     item,
			ItemVar:  p.ItemVar,
			IndexVar: p.IndexVar,
		})
		stepErr := rt.executeSteps(ctx, p.Steps, fmt.Sprintf("%s[%d]", step.ID, i))
		rt.RC.PopLoop()

		if stepErr == nil {
			continue
		}
		var brk breakSignal
		if errors.As(stepErr, &brk) {
			break
		}
		var cont continueSignal
		if errors.As(stepErr, &cont) {
			continue
		}
		return stepErr
	}
	return nil
}

func toSlice(v any) []any {
	if v == nil {
		return nil
	}
	switch tv := v.(type) {
	case []any:
		return tv
	case []string:
		out := make([]any, len(tv))
		for i, s := range tv {
			out[i] = s
		}
		return out
	case string:
		trimmed := strings.TrimSpace(tv)
		if trimmed == "" {
			return nil
		}
		var arr []any
		if json.Unmarshal([]byte(trimmed), &arr) == nil {
			return arr
		}
		parts := strings.Split(trimmed, ",")
		out := make([]any, 0, len(parts))
		for _, part := range parts {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return []any{v}
	}
}

// --- try ---

type tryParams struct {
	Steps    []Step `json:"steps"`
	Catch    []Step `json:"catch,omitempty"`
	Finally  []Step `json:"finally,omitempty"`
	ErrorVar string `json:"error_var,omitempty"`
}

type tryOp struct{}

func (*tryOp) Name() string        { return "try" }
func (*tryOp) IsInteractive() bool { return false }
func (*tryOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p tryParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if len(p.Steps) == 0 {
		return fmt.Errorf("try requires non-empty steps")
	}
	if len(p.Catch) == 0 && len(p.Finally) == 0 {
		return fmt.Errorf("try requires catch or finally steps")
	}
	if err := validateSteps(p.Steps, vctx); err != nil {
		return fmt.Errorf("steps: %w", err)
	}
	if err := validateSteps(p.Catch, vctx); err != nil {
		return fmt.Errorf("catch: %w", err)
	}
	if err := validateSteps(p.Finally, vctx); err != nil {
		return fmt.Errorf("finally: %w", err)
	}
	return nil
}
func (*tryOp) Execute(ctx context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p tryParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	err := rt.executeSteps(ctx, p.Steps, step.ID+".try")
	// Never swallow control signals (break/continue/return/halt/context cancel)
	if err != nil && !isControlSignal(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		if len(p.Catch) > 0 {
			if p.ErrorVar != "" {
				rt.RC.SetVar(p.ErrorVar, err.Error())
			}
			err = rt.executeSteps(ctx, p.Catch, step.ID+".catch")
		}
	}
	if len(p.Finally) > 0 {
		finErr := rt.executeSteps(ctx, p.Finally, step.ID+".finally")
		if err == nil {
			err = finErr
		}
	}
	return err
}

// --- call ---

type callParams struct {
	Domain     string            `json:"domain,omitempty"`
	Action     string            `json:"action"`
	Inputs     map[string]any    `json:"inputs,omitempty"`
	OutputsMap map[string]string `json:"outputs_map,omitempty"` // childOutputKey -> parentVarName
}

type callOp struct{}

func (*callOp) Name() string        { return "call" }
func (*callOp) IsInteractive() bool { return false }
func (*callOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	var p callParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Action) == "" {
		return fmt.Errorf("call requires non-empty action")
	}
	if vctx != nil && vctx.KnownTemplates != nil && !strings.Contains(p.Action, "{{") && !strings.Contains(p.Domain, "{{") {
		d := p.Domain
		if d == "" {
			d = vctx.Domain
		}
		if !vctx.KnownTemplates[templateKey(d, p.Action)] {
			return fmt.Errorf("call references missing template %s/%s", d, p.Action)
		}
	}
	return nil
}
func (*callOp) Execute(ctx context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p callParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	domain := strings.TrimSpace(rt.RC.InterpolateString(p.Domain))
	if domain == "" {
		domain = rt.Effective.Template.Domain
	}
	action := strings.TrimSpace(rt.RC.InterpolateString(p.Action))
	inputs := make(map[string]any, len(p.Inputs))
	for k, v := range p.Inputs {
		inputs[k] = rt.RC.InterpolateAny(v)
	}
	outs, err := rt.callSubTemplate(ctx, domain, action, inputs)
	if err != nil {
		return err
	}
	for childKey, parentVar := range p.OutputsMap {
		if val, ok := outs[childKey]; ok {
			rt.RC.SetVar(parentVar, val)
		}
	}
	return nil
}

// --- break / continue ---

type breakOp struct{}

func (*breakOp) Name() string        { return "break" }
func (*breakOp) IsInteractive() bool { return false }
func (*breakOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	if vctx != nil && !vctx.InsideLoop {
		return fmt.Errorf("break can only be used inside a while or for_each loop")
	}
	return nil
}
func (*breakOp) Execute(_ context.Context, _ *Runtime, _ *Step, _ json.RawMessage) error {
	return breakSignal{}
}

type continueOp struct{}

func (*continueOp) Name() string        { return "continue" }
func (*continueOp) IsInteractive() bool { return false }
func (*continueOp) Validate(raw json.RawMessage, vctx *ValidateContext) error {
	if vctx != nil && !vctx.InsideLoop {
		return fmt.Errorf("continue can only be used inside a while or for_each loop")
	}
	return nil
}
func (*continueOp) Execute(_ context.Context, _ *Runtime, _ *Step, _ json.RawMessage) error {
	return continueSignal{}
}

// --- return ---

type returnParams struct {
	Status  string         `json:"status,omitempty"` // succeeded (default), aborted, human_assist, agent_assist, failed
	Message string         `json:"message,omitempty"`
	Outputs map[string]any `json:"outputs,omitempty"`
}

type returnOp struct{}

func (*returnOp) Name() string        { return "return" }
func (*returnOp) IsInteractive() bool { return false }
func (*returnOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p returnParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	switch RunStatus(strings.ToLower(strings.TrimSpace(p.Status))) {
	case "", StatusSucceeded, StatusAborted, StatusHumanAssist, StatusAgentAssist, StatusFailed:
	default:
		return fmt.Errorf("return invalid status %q", p.Status)
	}
	return nil
}
func (*returnOp) Execute(_ context.Context, rt *Runtime, _ *Step, raw json.RawMessage) error {
	var p returnParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	var outs map[string]any
	if p.Outputs != nil {
		outs = make(map[string]any, len(p.Outputs))
		for k, v := range p.Outputs {
			outs[k] = rt.RC.InterpolateAny(v)
		}
	}
	return &returnSignal{
		status:  RunStatus(strings.ToLower(strings.TrimSpace(p.Status))),
		outputs: outs,
		message: rt.RC.InterpolateString(p.Message),
	}
}

// --- human_assist ---

type humanAssistParams struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type humanAssistOp struct{}

func (*humanAssistOp) Name() string        { return "human_assist" }
func (*humanAssistOp) IsInteractive() bool { return false }
func (*humanAssistOp) Validate(raw json.RawMessage, _ *ValidateContext) error {
	var p humanAssistParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	if strings.TrimSpace(p.Message) == "" {
		return fmt.Errorf("human_assist requires non-empty message")
	}
	return nil
}
func (*humanAssistOp) Execute(_ context.Context, rt *Runtime, step *Step, raw json.RawMessage) error {
	var p humanAssistParams
	if err := decodeStrict(raw, &p); err != nil {
		return err
	}
	msg := rt.RC.InterpolateString(p.Message)
	return &haltSignal{
		status: StatusHumanAssist,
		guard: &GuardResult{
			Name:    step.ID,
			Code:    rt.RC.InterpolateString(p.Code),
			Action:  "human_assist",
			Hook:    "step",
			StepID:  step.ID,
			Message: msg,
		},
		msg: msg,
	}
}
