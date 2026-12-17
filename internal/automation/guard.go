package automation

import (
	"context"
	"fmt"
	"strings"
)

// Guard lifecycle hook constants.
const (
	HookBeforeRun     = "before_run"
	HookAfterNavigate = "after_navigate"
	HookBeforeAction  = "before_action"
	HookAfterAction   = "after_action"
	HookOnError       = "on_error"
	HookAfterRun      = "after_run"
)

// DefaultGuardHooks are used when a Guard omits the "when" field.
var DefaultGuardHooks = []string{HookAfterNavigate, HookBeforeAction, HookOnError}

// ValidGuardHooks enumerates all recognized guard lifecycle hooks.
var ValidGuardHooks = map[string]bool{
	HookBeforeRun:     true,
	HookAfterNavigate: true,
	HookBeforeAction:  true,
	HookAfterAction:   true,
	HookOnError:       true,
	HookAfterRun:      true,
}

// ValidGuardActions enumerates all recognized guard actions.
var ValidGuardActions = map[string]bool{
	"":             true, // defaults to "abort"
	"abort":        true,
	"human_assist": true,
	"agent_assist": true,
	"recover":      true,
	"call":         true,
}

func guardAppliesToHook(g Guard, hook string) bool {
	hooks := g.When
	if len(hooks) == 0 {
		hooks = DefaultGuardHooks
	}
	for _, h := range hooks {
		if strings.EqualFold(strings.TrimSpace(h), hook) {
			return true
		}
	}
	return false
}

type guardOutcome int

const (
	guardNoMatch guardOutcome = iota
	guardRecovered
	guardHalted
)

// evaluateGuards runs every guard configured for hook.
// Returns guardRecovered if a recover/call guard fired and succeeded,
// guardHalted (with a haltSignal error) if human_assist/abort fired or recovery failed,
// or guardNoMatch if no guard condition matched.
func (rt *Runtime) evaluateGuards(ctx context.Context, hook, stepID string) (guardOutcome, error) {
	if rt.inGuardRecovery || len(rt.Effective.Guards) == 0 {
		return guardNoMatch, nil
	}

	recoveredAny := false
	for _, g := range rt.Effective.Guards {
		if !guardAppliesToHook(g, hook) {
			continue
		}
		matched, err := EvaluateCondition(ctx, rt, &g.Condition)
		if err != nil {
			// Guard condition evaluation transport error should not silently pass on context cancellation.
			if ctx.Err() != nil {
				return guardHalted, ctx.Err()
			}
			continue
		}
		if !matched {
			continue
		}

		action := strings.ToLower(strings.TrimSpace(g.Action))
		if action == "" {
			action = "abort"
		}
		msg := rt.RC.InterpolateString(g.Message)
		if msg == "" {
			msg = fmt.Sprintf("guard %q triggered at %s", g.Name, hook)
		}

		res := &GuardResult{
			Name:    g.Name,
			Code:    g.Code,
			Action:  action,
			Hook:    hook,
			StepID:  stepID,
			Message: msg,
		}

		switch action {
		case "human_assist":
			return guardHalted, &haltSignal{
				status: StatusHumanAssist,
				guard:  res,
				msg:    msg,
			}
		case "agent_assist":
			return guardHalted, &haltSignal{
				status: StatusAgentAssist,
				guard:  res,
				msg:    msg,
			}
		case "abort":
			return guardHalted, &haltSignal{
				status: StatusAborted,
				guard:  res,
				msg:    msg,
			}
		case "recover", "call":
			maxTrig := g.MaxTriggers
			if maxTrig <= 0 {
				maxTrig = DefaultMaxTriggers
			}
			count := rt.guardTriggers[g.Name]
			if count >= maxTrig {
				return guardHalted, &haltSignal{
					status: StatusFailed,
					guard:  res,
					msg:    fmt.Sprintf("guard %q exceeded max_triggers (%d)", g.Name, maxTrig),
				}
			}
			rt.guardTriggers[g.Name] = count + 1

			recErr := rt.runGuardRecovery(ctx, g)
			if recErr != nil {
				return guardHalted, &haltSignal{
					status: StatusFailed,
					guard:  res,
					msg:    fmt.Sprintf("guard %q recovery failed: %v", g.Name, recErr),
				}
			}
			rt.recoveredGuards = append(rt.recoveredGuards, g.Name)
			recoveredAny = true
		}
	}
	if recoveredAny {
		return guardRecovered, nil
	}
	return guardNoMatch, nil
}

func (rt *Runtime) runGuardRecovery(ctx context.Context, g Guard) error {
	prev := rt.inGuardRecovery
	rt.inGuardRecovery = true
	defer func() { rt.inGuardRecovery = prev }()

	if strings.EqualFold(g.Action, "call") {
		if g.Call == nil {
			return fmt.Errorf("guard %q action=call requires call spec", g.Name)
		}
		domain := g.Call.Domain
		if domain == "" {
			domain = rt.Effective.Template.Domain
		}
		inputs := make(map[string]any, len(g.Call.Inputs))
		for k, v := range g.Call.Inputs {
			inputs[k] = rt.RC.InterpolateAny(v)
		}
		_, err := rt.callSubTemplate(ctx, domain, g.Call.Action, inputs)
		return err
	}
	return rt.executeSteps(ctx, g.RecoverSteps, fmt.Sprintf("guard[%s]", g.Name))
}
