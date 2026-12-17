package recorder

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"browserd/internal/automation"
)

var nonIdentRe = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

// Compile transforms a captured RecordingSession into a validated Playbook v1.0 Template
// and a merged DomainProfile (when AutoMergeDomain is enabled).
func Compile(sess *RecordingSession, existingDomain *automation.DomainProfile, opts StopOptions) (*CompileResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("recording session is nil")
	}

	domain := normalizeDomain(sess.Domain)
	if domain == "" {
		for _, ev := range sess.Events {
			if d := domainFromURL(ev.URL); d != "" {
				domain = d
				break
			}
			if ev.Action == "navigate" {
				if d := domainFromURL(ev.InputValue); d != "" {
					domain = d
					break
				}
			}
		}
	}
	if domain == "" {
		return nil, fmt.Errorf("cannot infer target domain from recorded events; specify domain in record_start")
	}

	actionName := sanitizeIdentifier(sess.Action, "recorded_flow")

	// 1. Filter & coalesce raw events
	cleaned := coalesceEvents(filterRecordableEvents(sess.Events))
	if len(cleaned) == 0 && strings.TrimSpace(opts.ExtractOutputURL) == "" {
		return nil, fmt.Errorf("no recordable browser actions were captured")
	}

	// 2. Prepare DomainProfile (clone existing if merging)
	prof := initDomainProfile(domain, existingDomain, sess.AutoMergeDomain)

	// Map canonical target signature -> locator ref name for deduplication
	sigToRef := make(map[string]string, len(prof.Locators))
	for name, tgt := range prof.Locators {
		if sig := targetSignature(&tgt); sig != "" {
			sigToRef[sig] = name
		}
	}

	// 3. Build Template skeleton
	desc := strings.TrimSpace(sess.Description)
	if desc == "" {
		desc = fmt.Sprintf("Recorded playbook for %s/%s", domain, actionName)
	}
	captureOnFailure := true
	tmpl := &automation.Template{
		SchemaVersion: automation.SchemaVersion,
		ID:            fmt.Sprintf("%s-%s-v1", strings.ReplaceAll(domain, ".", "-"), strings.ReplaceAll(actionName, "_", "-")),
		Domain:        domain,
		Action:        actionName,
		Version:       1,
		Description:   desc,
		Defaults: &automation.DefaultsConfig{
			CaptureOnFailure: &captureOnFailure,
			DialogPolicy:     &automation.DialogPolicy{Mode: "dismiss"},
		},
		Inputs:  make(map[string]automation.InputSpec),
		Outputs: make(map[string]any),
		Steps:   make([]automation.Step, 0, len(cleaned)+2),
	}
	if !sess.AutoMergeDomain {
		tmpl.Locators = make(map[string]automation.Target)
	}

	bindings := make(map[string]string)
	registerLocator := func(tgt *automation.Target, hint string, fallbackPrefix string) *automation.Target {
		if tgt == nil || tgt.IsEmpty() {
			return nil
		}
		frame := strings.TrimSpace(tgt.Frame)
		stripped := cloneTargetWithoutFrame(tgt)
		if stripped.Ref != "" {
			return &automation.Target{Ref: stripped.Ref, Frame: frame}
		}

		sig := targetSignature(stripped)
		if sig != "" {
			if existingRef, ok := sigToRef[sig]; ok {
				return &automation.Target{Ref: existingRef, Frame: frame}
			}
		}

		base := sanitizeIdentifier(hint, fallbackPrefix)
		refName := uniqueLocatorName(base, prof.Locators, tmpl.Locators)
		if sess.AutoMergeDomain {
			prof.Locators[refName] = *stripped
		} else {
			tmpl.Locators[refName] = *stripped
		}
		if sig != "" {
			sigToRef[sig] = refName
		}
		return &automation.Target{Ref: refName, Frame: frame}
	}

	declareInput := func(name, inputType string) {
		if name == "" {
			return
		}
		if existing, ok := tmpl.Inputs[name]; ok {
			if existing.Type == "" && inputType != "" {
				existing.Type = inputType
				tmpl.Inputs[name] = existing
			}
			return
		}
		if inputType == "" {
			inputType = "string"
		}
		tmpl.Inputs[name] = automation.InputSpec{
			Type:     inputType,
			Required: true,
		}
	}

	stepIdx := 0
	nextStepID := func(prefix string) string {
		stepIdx++
		return fmt.Sprintf("%s_%d", sanitizeIdentifier(prefix, "step"), stepIdx)
	}

	needPostNavWait := false

	// Ensure every compiled playbook is self-contained: if the caller navigated
	// before calling record_start, prepend an initial navigate step using the
	// captured InitialURL (or first event's page URL) so replay always opens
	// the entry page first instead of failing on whatever page was left open.
	if len(cleaned) > 0 && cleaned[0].Action != "navigate" {
		entryURL := strings.TrimSpace(sess.InitialURL)
		if entryURL == "" {
			entryURL = strings.TrimSpace(cleaned[0].URL)
		}
		if strings.HasPrefix(entryURL, "http://") || strings.HasPrefix(entryURL, "https://") {
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID: nextStepID("navigate"),
				Op: "navigate",
				With: mustMarshal(map[string]any{
					"url":        entryURL,
					"wait_until": "settle",
				}),
			})
			needPostNavWait = true
		}
	}

	for _, ev := range cleaned {
		switch ev.Action {
		case "navigate":
			navURL := ev.InputValue
			if param := resolveParamName(ev.ParamName, navURL, sess.SampleInputs, false); param != "" {
				declareInput(param, "string")
				navURL = "{{inputs." + param + "}}"
				bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
			}
			with := map[string]any{
				"url":        navURL,
				"wait_until": "settle",
			}
			if ms := intOption(ev.Options, "wait_ms"); ms > 0 {
				with["settle_ms"] = ms
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("navigate"),
				Op:   "navigate",
				With: mustMarshal(with),
			})
			needPostNavWait = true

		case "reload", "go_back", "go_forward":
			with := map[string]any{}
			if wu := strOption(ev.Options, "wait_until"); wu != "" {
				with["wait_until"] = wu
			}
			if ms := intOption(ev.Options, "wait_ms"); ms > 0 {
				with["settle_ms"] = ms
			}
			if ev.Action == "reload" && boolOption(ev.Options, "ignore_cache") {
				with["ignore_cache"] = true
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID(ev.Action),
				Op:   ev.Action,
				With: mustMarshal(with),
			})
			needPostNavWait = true

		case "click", "submit":
			hint := firstNonEmpty(ev.ParamName, ev.SuggestedName)
			refTarget := registerLocator(ev.Target, hint, "click_target")
			if refTarget == nil {
				// submit without selector translates to press_key Enter
				if ev.Action == "submit" {
					tmpl.Steps = append(tmpl.Steps, automation.Step{
						ID:   nextStepID("press_key"),
						Op:   "press_key",
						With: mustMarshal(map[string]any{"key": "Enter"}),
					})
				}
				continue
			}
			if needPostNavWait {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			} else if len(tmpl.Steps) > 0 && tmpl.Steps[len(tmpl.Steps)-1].Op == "click" && isModalScopedTarget(ev.Target) {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_modal"), "visible", refTarget))
			}
			with := map[string]any{"target": refTarget}
			if btn := strOption(ev.Options, "button"); btn != "" && btn != "left" {
				with["button"] = btn
			}
			if cc := intOption(ev.Options, "click_count"); cc > 1 {
				with["click_count"] = cc
			}
			if v, ok := ev.Options["human"]; ok {
				with["human"] = v
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("click"),
				Op:   "click",
				With: mustMarshal(with),
			})

		case "hover":
			refTarget := registerLocator(ev.Target, ev.SuggestedName, "hover_target")
			if refTarget == nil {
				continue
			}
			if needPostNavWait {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			} else if len(tmpl.Steps) > 0 && tmpl.Steps[len(tmpl.Steps)-1].Op == "click" && isModalScopedTarget(ev.Target) {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_modal"), "visible", refTarget))
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("hover"),
				Op:   "hover",
				With: mustMarshal(map[string]any{"target": refTarget}),
			})

		case "type":
			val := ev.InputValue
			fromFile := ev.FromFile
			param := resolveParamName(ev.ParamName, val, sess.SampleInputs, fromFile)
			if param != "" {
				inType := "string"
				if fromFile {
					inType = "file"
				}
				declareInput(param, inType)
				val = "{{inputs." + param + "}}"
				bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
			}
			hint := firstNonEmpty(ev.ParamName, param, ev.SuggestedName)
			refTarget := registerLocator(ev.Target, hint, "input_field")
			if needPostNavWait && refTarget != nil {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			}
			with := map[string]any{"value": val}
			if refTarget != nil {
				with["target"] = refTarget
			}
			if boolOption(ev.Options, "clear_first") {
				with["clear"] = true
			}
			if fromFile {
				with["from_file"] = true
			}
			if mode := strOption(ev.Options, "mode"); mode != "" && mode != "auto" {
				with["mode"] = mode
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("type"),
				Op:   "type",
				With: mustMarshal(with),
			})

		case "paste":
			val := ev.InputValue
			fromFile := ev.FromFile
			isHTML := boolOption(ev.Options, "is_html")
			param := resolveParamName(ev.ParamName, val, sess.SampleInputs, fromFile)
			if param != "" {
				inType := "string"
				if fromFile {
					inType = "file"
				}
				declareInput(param, inType)
				val = "{{inputs." + param + "}}"
				bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
			}
			hint := firstNonEmpty(ev.ParamName, param, ev.SuggestedName)
			refTarget := registerLocator(ev.Target, hint, "editor")
			if needPostNavWait && refTarget != nil {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			}
			with := map[string]any{}
			if fromFile {
				with["file_path"] = val
				with["from_file"] = true
			} else if isHTML {
				with["html"] = val
			} else {
				with["text"] = val
			}
			if refTarget != nil {
				with["target"] = refTarget
			}
			if boolOption(ev.Options, "clear_first") {
				with["clear"] = true
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("paste"),
				Op:   "paste",
				With: mustMarshal(with),
			})

		case "press_key":
			if strings.TrimSpace(ev.InputValue) == "" {
				continue
			}
			with := map[string]any{"key": ev.InputValue}
			if rep := intOption(ev.Options, "repeat"); rep > 1 {
				with["repeat"] = rep
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("press_key"),
				Op:   "press_key",
				With: mustMarshal(with),
			})

		case "select_option":
			refTarget := registerLocator(ev.Target, firstNonEmpty(ev.ParamName, ev.SuggestedName), "select_field")
			if refTarget == nil {
				continue
			}
			if needPostNavWait {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			} else if len(tmpl.Steps) > 0 && tmpl.Steps[len(tmpl.Steps)-1].Op == "click" && isModalScopedTarget(ev.Target) {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_modal"), "visible", refTarget))
			}
			with := map[string]any{"target": refTarget}
			if v := strOption(ev.Options, "value"); v != "" {
				if param := resolveParamName(ev.ParamName, v, sess.SampleInputs, false); param != "" {
					declareInput(param, "string")
					v = "{{inputs." + param + "}}"
					bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
				}
				with["value"] = v
			} else if l := strOption(ev.Options, "label"); l != "" {
				if param := resolveParamName(ev.ParamName, l, sess.SampleInputs, false); param != "" {
					declareInput(param, "string")
					l = "{{inputs." + param + "}}"
					bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
				}
				with["label"] = l
			} else if idx, ok := ev.Options["index"]; ok {
				with["index"] = idx
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("select"),
				Op:   "select",
				With: mustMarshal(with),
			})

		case "check":
			refTarget := registerLocator(ev.Target, firstNonEmpty(ev.ParamName, ev.SuggestedName), "checkbox")
			if refTarget == nil {
				continue
			}
			if needPostNavWait {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_ready"), "visible", refTarget))
				needPostNavWait = false
			} else if len(tmpl.Steps) > 0 && tmpl.Steps[len(tmpl.Steps)-1].Op == "click" && isModalScopedTarget(ev.Target) {
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_modal"), "visible", refTarget))
			}
			with := map[string]any{"target": refTarget}
			if v, ok := ev.Options["checked"]; ok {
				with["checked"] = v
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("check"),
				Op:   "check",
				With: mustMarshal(with),
			})

		case "upload_file":
			paths := make([]string, 0, len(ev.InputValues))
			rawPaths := ev.InputValues
			if len(rawPaths) == 0 && ev.InputValue != "" {
				rawPaths = []string{ev.InputValue}
			}
			matchedParam := ""
			for i, p := range rawPaths {
				explicit := ""
				if i == 0 {
					explicit = ev.ParamName
				}
				if param := resolveParamName(explicit, p, sess.SampleInputs, true); param != "" {
					declareInput(param, "file")
					paths = append(paths, "{{inputs."+param+"}}")
					matchedParam = param
					bindings[fmt.Sprintf("seq_%d", ev.Seq)] = "inputs." + param
				} else {
					paths = append(paths, p)
				}
			}
			if len(paths) == 0 {
				continue
			}
			hint := firstNonEmpty(ev.ParamName, matchedParam, ev.SuggestedName)
			if hint != "" && !strings.HasSuffix(hint, "_file_input") {
				hint = hint + "_file_input"
			}
			refTarget := registerLocator(ev.Target, hint, "file_input")
			if refTarget == nil {
				continue
			}
			if needPostNavWait {
				// File inputs are frequently visually hidden; wait for DOM attachment.
				tmpl.Steps = append(tmpl.Steps, buildWaitStep(nextStepID("wait_file_input"), "attached", refTarget))
				needPostNavWait = false
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID: nextStepID("upload_file"),
				Op: "upload_file",
				With: mustMarshal(map[string]any{
					"target": refTarget,
					"paths":  paths,
				}),
			})

		case "scroll":
			with := map[string]any{}
			if ev.Target != nil && !ev.Target.IsEmpty() {
				with["target"] = registerLocator(ev.Target, ev.SuggestedName, "scroll_container")
			}
			if to := strOption(ev.Options, "to"); to != "" {
				with["to"] = to
			}
			if dx := intOption(ev.Options, "delta_x"); dx != 0 {
				with["delta_x"] = dx
			}
			if dy := intOption(ev.Options, "delta_y"); dy != 0 {
				with["delta_y"] = dy
			}
			if len(with) == 0 {
				continue
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("scroll"),
				Op:   "scroll",
				With: mustMarshal(with),
			})

		case "drag_drop":
			fromRef := registerLocator(ev.Target, ev.SuggestedName, "drag_source")
			toRef := registerLocator(ev.Secondary, "", "drag_target")
			if fromRef == nil || toRef == nil {
				continue
			}
			with := map[string]any{"from": fromRef, "to": toRef}
			if steps := intOption(ev.Options, "steps"); steps > 0 {
				with["steps"] = steps
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("drag_drop"),
				Op:   "drag_drop",
				With: mustMarshal(with),
			})

		case "wait_for_selector":
			refTarget := registerLocator(ev.Target, ev.SuggestedName, "wait_target")
			if refTarget == nil {
				continue
			}
			state := strOption(ev.Options, "state")
			if state == "" {
				state = "visible"
			}
			if state == "detached" {
				state = "hidden"
			}
			step := buildWaitStep(nextStepID("wait"), state, refTarget)
			if ms := intOption(ev.Options, "wait_ms"); ms > 0 {
				step.TimeoutMs = ms
			}
			tmpl.Steps = append(tmpl.Steps, step)
			needPostNavWait = false

		case "tab_new":
			with := map[string]any{}
			if ev.InputValue != "" {
				with["url"] = ev.InputValue
			}
			if alias := strOption(ev.Options, "alias"); alias != "" {
				with["alias"] = alias
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("tab_new"),
				Op:   "tab.new",
				With: mustMarshal(with),
			})
			needPostNavWait = true

		case "tab_switch":
			with := map[string]any{}
			for _, k := range []string{"alias", "index", "url_contains", "title_contains", "latest", "main"} {
				if v, ok := ev.Options[k]; ok {
					with[k] = v
				}
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("tab_switch"),
				Op:   "tab.switch",
				With: mustMarshal(with),
			})

		case "tab_close":
			with := map[string]any{}
			if alias := strOption(ev.Options, "alias"); alias != "" {
				with["alias"] = alias
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("tab_close"),
				Op:   "tab.close",
				With: mustMarshal(with),
			})

		case "frame_switch":
			with := map[string]any{}
			for _, k := range []string{"selector", "url_contains", "main"} {
				if v, ok := ev.Options[k]; ok {
					with[k] = v
				}
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("frame_switch"),
				Op:   "frame.switch",
				With: mustMarshal(with),
			})

		case "dialog_policy":
			with := map[string]any{}
			if mode := strOption(ev.Options, "dialog_action"); mode != "" {
				with["mode"] = mode
			}
			if pt := strOption(ev.Options, "prompt_text"); pt != "" {
				with["prompt_text"] = pt
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("dialog_policy"),
				Op:   "dialog.set_policy",
				With: mustMarshal(with),
			})

		case "extract":
			outKey := sanitizeIdentifier(strOption(ev.Options, "output_key"), "")
			if outKey == "" {
				continue
			}
			with := map[string]any{
				"as": outKey,
			}
			if src := strOption(ev.Options, "source"); src != "" {
				with["source"] = src
			}
			if attr := strOption(ev.Options, "attr"); attr != "" {
				with["attr"] = attr
			}
			if rx := strOption(ev.Options, "regex"); rx != "" {
				with["regex"] = rx
			}
			if ev.Target != nil && !ev.Target.IsEmpty() {
				stepTarget := registerLocator(ev.Target, outKey, "extract_target")
				if stepTarget != nil {
					with["target"] = stepTarget
				}
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{
				ID:   nextStepID("extract_" + outKey),
				Op:   "extract",
				With: mustMarshal(with),
			})
			tmpl.Outputs[outKey] = "{{vars." + outKey + "}}"
		}
	}

	// Optional final URL extraction step (e.g. draft_url / published_url)
	if outName := sanitizeIdentifier(opts.ExtractOutputURL, ""); outName != "" {
		tmpl.Steps = append(tmpl.Steps, automation.Step{
			ID: nextStepID("extract_" + outName),
			Op: "extract",
			With: mustMarshal(map[string]any{
				"source": "url",
				"as":     outName,
			}),
		})
		tmpl.Outputs[outName] = "{{vars." + outName + "}}"
	}

	if len(tmpl.Inputs) == 0 {
		tmpl.Inputs = nil
	}
	if len(tmpl.Outputs) == 0 {
		tmpl.Outputs = nil
	}
	if len(tmpl.Locators) == 0 {
		tmpl.Locators = nil
	}

	// 4. Static Schema v1.0 Validation
	reg := automation.DefaultRegistry()
	var validationErrors []string
	var validateProf *automation.DomainProfile
	if sess.AutoMergeDomain {
		validateProf = prof
		if err := automation.ValidateDomainProfile(prof, reg); err != nil {
			validationErrors = append(validationErrors, err.Error())
		}
	}
	if err := automation.ValidateTemplate(tmpl, validateProf, reg); err != nil {
		validationErrors = append(validationErrors, err.Error())
	}

	result := &CompileResult{
		Domain:            domain,
		Action:            actionName,
		Template:          tmpl,
		Trace:             sess.Events,
		ParameterBindings: bindings,
		ValidationErrors:  validationErrors,
		Valid:             len(validationErrors) == 0,
	}
	if sess.AutoMergeDomain {
		result.DomainProfile = prof
	}
	return result, nil
}

func initDomainProfile(domain string, existing *automation.DomainProfile, autoMerge bool) *automation.DomainProfile {
	if !autoMerge {
		return &automation.DomainProfile{
			SchemaVersion: automation.SchemaVersion,
			Domain:        domain,
			Locators:      make(map[string]automation.Target),
		}
	}
	if existing != nil {
		// Deep-copy existing profile so we never mutate cached store pointers in place.
		raw, _ := json.Marshal(existing)
		var cp automation.DomainProfile
		if err := json.Unmarshal(raw, &cp); err == nil {
			if cp.SchemaVersion == "" {
				cp.SchemaVersion = automation.SchemaVersion
			}
			if cp.Domain == "" {
				cp.Domain = domain
			}
			if cp.Locators == nil {
				cp.Locators = make(map[string]automation.Target)
			}
			return &cp
		}
	}
	return &automation.DomainProfile{
		SchemaVersion: automation.SchemaVersion,
		Domain:        domain,
		Version:       1,
		Description:   fmt.Sprintf("Domain profile for %s (generated by lok-browser recorder)", domain),
		Locators:      make(map[string]automation.Target),
		Guards: []automation.Guard{
			{
				Name:    "login_required",
				Code:    "login_required",
				Message: "检测到页面跳转至登录页或登录态已过期，请人工登录后重试",
				When:    []string{"after_navigate", "on_error"},
				Action:  "human_assist",
				Condition: automation.ConditionExpr{
					Any: []automation.ConditionExpr{
						{Type: "url_contains", Value: "/login"},
						{Type: "url_contains", Value: "signin"},
					},
				},
			},
		},
	}
}

func isModalScopedTarget(tgt *automation.Target) bool {
	if tgt == nil {
		return false
	}
	for _, loc := range tgt.InlineLocators() {
		if strings.Contains(loc.XPath, "@role='dialog'") || strings.Contains(loc.XPath, "@aria-modal='true'") {
			return true
		}
	}
	return false
}

func buildWaitStep(id, condType string, target *automation.Target) automation.Step {
	return automation.Step{
		ID:        id,
		Op:        "wait",
		TimeoutMs: 15000,
		With: mustMarshal(map[string]any{
			"condition": map[string]any{
				"type":   condType,
				"target": target,
			},
		}),
	}
}

func filterRecordableEvents(events []RecordedEvent) []RecordedEvent {
	out := make([]RecordedEvent, 0, len(events))
	for _, ev := range events {
		switch ev.Action {
		case "navigate", "reload", "go_back", "go_forward",
			"click", "submit", "hover", "type", "paste", "press_key",
			"select_option", "check", "upload_file", "scroll", "drag_drop",
			"wait_for_selector", "extract",
			"tab_new", "tab_switch", "tab_close", "frame_switch", "dialog_policy":
			out = append(out, ev)
		}
	}
	return out
}

func coalesceEvents(events []RecordedEvent) []RecordedEvent {
	if len(events) <= 1 {
		return events
	}
	out := make([]RecordedEvent, 0, len(events))
	for i := 0; i < len(events); i++ {
		cur := events[i]
		// Coalesce click immediately followed by type on the exact same target.
		if cur.Action == "click" && i+1 < len(events) && events[i+1].Action == "type" {
			next := events[i+1]
			if sameTarget(cur.Target, next.Target) {
				continue
			}
		}
		// Coalesce superseded type on the exact same target when next clears the field first.
		if cur.Action == "type" && i+1 < len(events) && events[i+1].Action == "type" {
			next := events[i+1]
			if boolOption(next.Options, "clear_first") && sameTarget(cur.Target, next.Target) {
				continue
			}
		}
		out = append(out, cur)
	}
	return out
}

func sameTarget(a, b *automation.Target) bool {
	if a == nil || b == nil || a.IsEmpty() || b.IsEmpty() {
		return false
	}
	if strings.TrimSpace(a.Frame) != strings.TrimSpace(b.Frame) {
		return false
	}
	return targetSignature(cloneTargetWithoutFrame(a)) == targetSignature(cloneTargetWithoutFrame(b))
}

func cloneTargetWithoutFrame(t *automation.Target) *automation.Target {
	if t == nil {
		return nil
	}
	cp := *t
	cp.Frame = ""
	if len(t.Any) > 0 {
		cp.Any = make([]automation.Locator, len(t.Any))
		copy(cp.Any, t.Any)
	}
	return &cp
}

func targetSignature(t *automation.Target) string {
	if t == nil || t.IsEmpty() {
		return ""
	}
	b, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	return string(b)
}

// resolveParamName checks explicit param_name first, then reverse-matches rawValue against sampleInputs.
func resolveParamName(explicit, rawValue string, sampleInputs map[string]any, isFile bool) string {
	if name := sanitizeIdentifier(explicit, ""); name != "" {
		return name
	}
	if len(sampleInputs) == 0 || strings.TrimSpace(rawValue) == "" {
		return ""
	}

	keys := make([]string, 0, len(sampleInputs))
	for k := range sampleInputs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	trimmedRaw := strings.TrimSpace(rawValue)
	cleanRawPath := normalizePathForCompare(trimmedRaw)
	rawBase := strings.ToLower(path.Base(cleanRawPath))

	for _, k := range keys {
		v := sampleInputs[k]
		switch typed := v.(type) {
		case string:
			trimmedSample := strings.TrimSpace(typed)
			if trimmedSample == "" {
				continue
			}
			if trimmedRaw == trimmedSample {
				return sanitizeIdentifier(k, "")
			}
			if isFile {
				cleanSample := normalizePathForCompare(trimmedSample)
				if strings.EqualFold(cleanRawPath, cleanSample) ||
					(rawBase != "" && rawBase != "." && strings.EqualFold(rawBase, path.Base(cleanSample))) {
					return sanitizeIdentifier(k, "")
				}
			}
		case []any:
			for _, elem := range typed {
				if s, ok := elem.(string); ok && strings.TrimSpace(s) == trimmedRaw {
					return sanitizeIdentifier(k, "")
				}
			}
		case []string:
			for _, s := range typed {
				if strings.TrimSpace(s) == trimmedRaw {
					return sanitizeIdentifier(k, "")
				}
			}
		}
	}
	return ""
}

func normalizePathForCompare(raw string) string {
	return path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`))
}

func uniqueLocatorName(base string, domainLocs, tmplLocs map[string]automation.Target) string {
	exists := func(name string) bool {
		if _, ok := domainLocs[name]; ok {
			return true
		}
		if _, ok := tmplLocs[name]; ok {
			return true
		}
		return false
	}
	if !exists(base) {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if !exists(cand) {
			return cand
		}
	}
}

func normalizeDomain(raw string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if d := domainFromURL(s); d != "" {
			return d
		}
	}
	s = strings.TrimPrefix(s, "www.")
	s = strings.Trim(s, "./ ")
	return s
}

func domainFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	host = strings.TrimPrefix(host, "www.")
	return host
}

func sanitizeIdentifier(raw, fallback string) string {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return fallback
	}
	// Keep ASCII letters/digits/underscores; collapse separators.
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) && r < 128 || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
		} else if r == '-' || r == ' ' || r == '.' || r == '/' {
			b.WriteByte('_')
		}
	}
	clean := nonIdentRe.ReplaceAllString(b.String(), "_")
	clean = strings.Trim(clean, "_")
	if clean == "" {
		return fallback
	}
	if len(clean) > 40 {
		clean = strings.TrimRight(clean[:40], "_")
	}
	if clean == "" {
		return fallback
	}
	return clean
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func strOption(opts map[string]any, key string) string {
	if opts == nil {
		return ""
	}
	if v, ok := opts[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func intOption(opts map[string]any, key string) int {
	if opts == nil {
		return 0
	}
	switch v := opts[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func boolOption(opts map[string]any, key string) bool {
	if opts == nil {
		return false
	}
	if v, ok := opts[key].(bool); ok {
		return v
	}
	return false
}

func mustMarshal(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
