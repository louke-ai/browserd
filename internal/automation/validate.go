package automation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ValidateContext carries static scope information during template validation.
type ValidateContext struct {
	Registry       *Registry
	Domain         string
	KnownLocators  map[string]bool
	KnownTemplates map[string]bool
	InsideLoop     bool
}

// ValidationReport summarizes static validation across a templates directory.
type ValidationReport struct {
	Valid          bool     `json:"valid"`
	Dir            string   `json:"dir"`
	DomainProfiles int      `json:"domain_profiles"`
	Templates      int      `json:"templates"`
	Errors         []string `json:"errors,omitempty"`
}

func isValidSchemaVersion(v string) bool {
	s := strings.TrimSpace(v)
	return s == SchemaVersion || s == "1"
}

var validInputTypes = map[string]bool{
	"":        true,
	"string":  true,
	"number":  true,
	"boolean": true,
	"file":    true,
	"array":   true,
	"object":  true,
}

// ValidateDomainProfile checks that a DomainProfile conforms to Schema v1.0.
func ValidateDomainProfile(prof *DomainProfile, reg *Registry) error {
	if prof == nil {
		return fmt.Errorf("domain profile is nil")
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	if !isValidSchemaVersion(prof.SchemaVersion) {
		return fmt.Errorf("domain profile %q must specify schema_version %q (got %q)", prof.Domain, SchemaVersion, prof.SchemaVersion)
	}
	if strings.TrimSpace(prof.Domain) == "" {
		return fmt.Errorf("domain profile requires non-empty domain")
	}
	knownLocs := make(map[string]bool, len(prof.Locators))
	for name, target := range prof.Locators {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("domain %s has empty locator name", prof.Domain)
		}
		if err := validateTarget(&target, nil); err != nil {
			return fmt.Errorf("domain %s locator %q: %w", prof.Domain, name, err)
		}
		knownLocs[name] = true
	}
	vctx := &ValidateContext{
		Registry:      reg,
		Domain:        prof.Domain,
		KnownLocators: knownLocs,
	}
	if err := validateGuards(prof.Guards, vctx); err != nil {
		return fmt.Errorf("domain %s guards: %w", prof.Domain, err)
	}
	if prof.Defaults != nil {
		if err := validateDefaults(prof.Defaults); err != nil {
			return fmt.Errorf("domain %s defaults: %w", prof.Domain, err)
		}
	}
	return nil
}

// ValidateTemplate checks that a Template (and optional DomainProfile) conforms to Schema v1.0.
func ValidateTemplate(tmpl *Template, prof *DomainProfile, reg *Registry) error {
	return validateTemplateWithCatalog(tmpl, prof, reg, nil)
}

func validateTemplateWithCatalog(tmpl *Template, prof *DomainProfile, reg *Registry, knownTemplates map[string]bool) error {
	if tmpl == nil {
		return fmt.Errorf("template is nil")
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	if !isValidSchemaVersion(tmpl.SchemaVersion) {
		return fmt.Errorf("template %s/%s must specify schema_version %q (got %q)", tmpl.Domain, tmpl.Action, SchemaVersion, tmpl.SchemaVersion)
	}
	if strings.TrimSpace(tmpl.ID) == "" {
		return fmt.Errorf("template %s/%s requires non-empty id", tmpl.Domain, tmpl.Action)
	}
	if strings.TrimSpace(tmpl.Domain) == "" {
		return fmt.Errorf("template %q requires non-empty domain", tmpl.ID)
	}
	if strings.TrimSpace(tmpl.Action) == "" {
		return fmt.Errorf("template %q requires non-empty action", tmpl.ID)
	}
	if len(tmpl.Steps) == 0 {
		return fmt.Errorf("template %s/%s must contain at least one step", tmpl.Domain, tmpl.Action)
	}

	for name, spec := range tmpl.Inputs {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("template %s/%s has empty input name", tmpl.Domain, tmpl.Action)
		}
		if !validInputTypes[strings.ToLower(strings.TrimSpace(spec.Type))] {
			return fmt.Errorf("template %s/%s input %q has invalid type %q", tmpl.Domain, tmpl.Action, name, spec.Type)
		}
	}
	if tmpl.Defaults != nil {
		if err := validateDefaults(tmpl.Defaults); err != nil {
			return fmt.Errorf("template %s/%s defaults: %w", tmpl.Domain, tmpl.Action, err)
		}
	}

	knownLocs := make(map[string]bool)
	if prof != nil && tmpl.InheritDomain.inheritLocators() {
		for name := range prof.Locators {
			knownLocs[name] = true
		}
	}
	for name, target := range tmpl.Locators {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("template %s/%s has empty locator name", tmpl.Domain, tmpl.Action)
		}
		if err := validateTarget(&target, nil); err != nil {
			return fmt.Errorf("template %s/%s locator %q: %w", tmpl.Domain, tmpl.Action, name, err)
		}
		knownLocs[name] = true
	}

	vctx := &ValidateContext{
		Registry:       reg,
		Domain:         tmpl.Domain,
		KnownLocators:  knownLocs,
		KnownTemplates: knownTemplates,
	}

	if err := validateGuards(tmpl.Guards, vctx); err != nil {
		return fmt.Errorf("template %s/%s guards: %w", tmpl.Domain, tmpl.Action, err)
	}
	if err := validateSteps(tmpl.Steps, vctx); err != nil {
		return fmt.Errorf("template %s/%s: %w", tmpl.Domain, tmpl.Action, err)
	}
	return nil
}

func validateDefaults(d *DefaultsConfig) error {
	if d.StepTimeoutMs < 0 || d.StepTimeoutMs > HardMaxStepTimeoutMs {
		return fmt.Errorf("step_timeout_ms %d out of range [0,%d]", d.StepTimeoutMs, HardMaxStepTimeoutMs)
	}
	if d.Retry != nil {
		if d.Retry.MaxAttempts < 0 || d.Retry.MaxAttempts > 10 {
			return fmt.Errorf("retry.max_attempts %d out of range [0,10]", d.Retry.MaxAttempts)
		}
		if d.Retry.BackoffMs < 0 || d.Retry.JitterMs < 0 {
			return fmt.Errorf("retry backoff_ms and jitter_ms must be >= 0")
		}
	}
	if d.DialogPolicy != nil {
		m := strings.ToLower(strings.TrimSpace(d.DialogPolicy.Mode))
		if m != "" && m != "accept" && m != "dismiss" {
			return fmt.Errorf("invalid dialog_policy.mode %q (expected 'accept' or 'dismiss')", d.DialogPolicy.Mode)
		}
	}
	return nil
}

func validateSteps(steps []Step, vctx *ValidateContext) error {
	seenIDs := make(map[string]bool, len(steps))
	for i, st := range steps {
		if strings.TrimSpace(st.ID) == "" {
			return fmt.Errorf("step[%d] requires non-empty id", i)
		}
		if seenIDs[st.ID] {
			return fmt.Errorf("duplicate step id %q in same block", st.ID)
		}
		seenIDs[st.ID] = true

		if strings.TrimSpace(st.Op) == "" {
			return fmt.Errorf("step %q requires non-empty op", st.ID)
		}
		if st.OnError != "" && st.OnError != "fail" && st.OnError != "continue" {
			return fmt.Errorf("step %q has invalid on_error %q", st.ID, st.OnError)
		}
		if st.TimeoutMs < 0 || st.TimeoutMs > HardMaxStepTimeoutMs {
			return fmt.Errorf("step %q timeout_ms %d out of range [0,%d]", st.ID, st.TimeoutMs, HardMaxStepTimeoutMs)
		}
		if st.Retry != nil && (st.Retry.MaxAttempts < 0 || st.Retry.MaxAttempts > 10) {
			return fmt.Errorf("step %q retry.max_attempts %d out of range [0,10]", st.ID, st.Retry.MaxAttempts)
		}
		if st.When != nil && !st.When.IsEmpty() {
			if err := validateCondition(st.When, vctx); err != nil {
				return fmt.Errorf("step %q when: %w", st.ID, err)
			}
		}

		handler, ok := vctx.Registry.Get(st.Op)
		if !ok {
			return fmt.Errorf("step %q uses unsupported op %q", st.ID, st.Op)
		}
		if err := handler.Validate(st.With, vctx); err != nil {
			return fmt.Errorf("step %q (%s): %w", st.ID, st.Op, err)
		}
	}
	return nil
}

func validateTarget(t *Target, vctx *ValidateContext) error {
	if t == nil || t.IsEmpty() {
		return fmt.Errorf("target is required")
	}
	if t.Ref != "" && !strings.Contains(t.Ref, "{{") && vctx != nil && vctx.KnownLocators != nil {
		if !vctx.KnownLocators[t.Ref] {
			return fmt.Errorf("target.ref %q is not defined in template or domain locators", t.Ref)
		}
	}
	for i, loc := range t.InlineLocators() {
		if loc.Strategy() == "" {
			return fmt.Errorf("locator[%d] must specify css, ax, text, xpath, or coords", i)
		}
		if loc.AX != nil && strings.TrimSpace(loc.AX.Role) == "" && strings.TrimSpace(loc.AX.Name) == "" {
			return fmt.Errorf("locator[%d].ax requires role or name", i)
		}
		if loc.Coords != nil && (loc.Coords.X <= 0 || loc.Coords.Y <= 0) {
			return fmt.Errorf("locator[%d].coords requires positive x and y", i)
		}
	}
	return nil
}

func validateCondition(c *ConditionExpr, vctx *ValidateContext) error {
	if c == nil || c.IsEmpty() {
		return fmt.Errorf("condition is empty")
	}
	if len(c.All) > 0 {
		for i := range c.All {
			if err := validateCondition(&c.All[i], vctx); err != nil {
				return fmt.Errorf("all[%d]: %w", i, err)
			}
		}
		return nil
	}
	if len(c.Any) > 0 {
		for i := range c.Any {
			if err := validateCondition(&c.Any[i], vctx); err != nil {
				return fmt.Errorf("any[%d]: %w", i, err)
			}
		}
		return nil
	}
	if c.Not != nil {
		return validateCondition(c.Not, vctx)
	}

	kind := strings.ToLower(strings.TrimSpace(c.Type))
	if !ValidConditionTypes[kind] {
		return fmt.Errorf("unsupported condition type %q", c.Type)
	}
	switch kind {
	case "exists", "attached", "visible", "hidden", "enabled", "disabled", "checked", "count_gte", "count_eq":
		if err := validateTarget(c.Target, vctx); err != nil {
			return fmt.Errorf("condition %q: %w", kind, err)
		}
	case "url_contains", "title_contains", "text_contains":
		if strings.TrimSpace(c.Value) == "" {
			return fmt.Errorf("condition %q requires non-empty value", kind)
		}
		if c.Target != nil && !c.Target.IsEmpty() {
			if err := validateTarget(c.Target, vctx); err != nil {
				return fmt.Errorf("condition %q target: %w", kind, err)
			}
		}
	case "url_matches":
		if strings.TrimSpace(c.Value) == "" {
			return fmt.Errorf("condition url_matches requires non-empty regex value")
		}
		if !strings.Contains(c.Value, "{{") {
			if _, err := regexp.Compile(c.Value); err != nil {
				return fmt.Errorf("condition url_matches invalid regex %q: %w", c.Value, err)
			}
		}
	case "cookie_exists", "cookie_equals", "storage_exists", "storage_equals":
		if strings.TrimSpace(c.Name) == "" {
			return fmt.Errorf("condition %q requires non-empty name", kind)
		}
	case "var_equals", "var_contains", "var_empty", "var_truthy", "var_defined":
		if strings.TrimSpace(c.Var) == "" {
			return fmt.Errorf("condition %q requires non-empty var", kind)
		}
	}
	return nil
}

func validateGuards(guards []Guard, vctx *ValidateContext) error {
	seen := make(map[string]bool, len(guards))
	for i, g := range guards {
		if strings.TrimSpace(g.Name) == "" {
			return fmt.Errorf("guard[%d] requires non-empty name", i)
		}
		if seen[g.Name] {
			return fmt.Errorf("duplicate guard name %q", g.Name)
		}
		seen[g.Name] = true

		for _, h := range g.When {
			if !ValidGuardHooks[strings.ToLower(strings.TrimSpace(h))] {
				return fmt.Errorf("guard %q has invalid hook %q", g.Name, h)
			}
		}
		action := strings.ToLower(strings.TrimSpace(g.Action))
		if !ValidGuardActions[action] {
			return fmt.Errorf("guard %q has invalid action %q", g.Name, g.Action)
		}
		if err := validateCondition(&g.Condition, vctx); err != nil {
			return fmt.Errorf("guard %q condition: %w", g.Name, err)
		}
		if action == "recover" {
			if len(g.RecoverSteps) == 0 {
				return fmt.Errorf("guard %q action=recover requires non-empty recover_steps", g.Name)
			}
			if err := validateSteps(g.RecoverSteps, vctx); err != nil {
				return fmt.Errorf("guard %q recover_steps: %w", g.Name, err)
			}
		}
		if action == "call" {
			if g.Call == nil || strings.TrimSpace(g.Call.Action) == "" {
				return fmt.Errorf("guard %q action=call requires call.action", g.Name)
			}
			if vctx != nil && vctx.KnownTemplates != nil {
				d := g.Call.Domain
				if d == "" {
					d = vctx.Domain
				}
				if !vctx.KnownTemplates[templateKey(d, g.Call.Action)] {
					return fmt.Errorf("guard %q calls missing template %s/%s", g.Name, d, g.Call.Action)
				}
			}
		}
	}
	return nil
}

// ValidateDir loads and statically validates all domain profiles (_domains/*.json) and templates (*.json)
// inside dir, including cross-template call reference existence and cycle detection.
func ValidateDir(dir string, reg *Registry) (ValidationReport, error) {
	if reg == nil {
		reg = DefaultRegistry()
	}
	report := ValidationReport{
		Valid: true,
		Dir:   dir,
	}
	addErr := func(msg string) {
		report.Valid = false
		report.Errors = append(report.Errors, msg)
	}

	profiles := make(map[string]*DomainProfile)
	domainsDir := filepath.Join(dir, DomainsSubdir)
	if entries, err := os.ReadDir(domainsDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(domainsDir, entry.Name()))
			if err != nil {
				addErr(fmt.Sprintf("read domain profile %s: %v", entry.Name(), err))
				continue
			}
			var prof DomainProfile
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&prof); err != nil {
				addErr(fmt.Sprintf("parse domain profile %s: %v", entry.Name(), err))
				continue
			}
			expected := prof.Domain + ".json"
			if entry.Name() != expected {
				addErr(fmt.Sprintf("domain profile filename %q does not match domain %q", entry.Name(), expected))
				continue
			}
			if err := ValidateDomainProfile(&prof, reg); err != nil {
				addErr(fmt.Sprintf("validate domain profile %s: %v", entry.Name(), err))
				continue
			}
			profiles[prof.Domain] = &prof
			report.DomainProfiles++
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return report, fmt.Errorf("read templates dir %q: %w", dir, err)
	}

	loaded := make(map[string]*Template)
	known := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			addErr(fmt.Sprintf("read template %s: %v", entry.Name(), err))
			continue
		}
		var tmpl Template
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&tmpl); err != nil {
			addErr(fmt.Sprintf("parse template %s: %v", entry.Name(), err))
			continue
		}
		expected := templateKey(tmpl.Domain, tmpl.Action) + ".json"
		if entry.Name() != expected {
			addErr(fmt.Sprintf("template filename %q does not match <domain>_<action>.json (%q)", entry.Name(), expected))
			continue
		}
		key := templateKey(tmpl.Domain, tmpl.Action)
		loaded[key] = &tmpl
		known[key] = true
		report.Templates++
	}

	for key, tmpl := range loaded {
		prof := profiles[tmpl.Domain]
		if err := validateTemplateWithCatalog(tmpl, prof, reg, known); err != nil {
			addErr(fmt.Sprintf("validate %s.json: %v", key, err))
		}
	}

	// Static cycle check across call graph
	if err := detectCallCycles(loaded); err != nil {
		addErr(err.Error())
	}

	if !report.Valid {
		return report, fmt.Errorf("template validation failed with %d error(s): %s", len(report.Errors), strings.Join(report.Errors, "; "))
	}
	return report, nil
}

func detectCallCycles(templates map[string]*Template) error {
	graph := make(map[string][]string, len(templates))
	for key, tmpl := range templates {
		var deps []string
		collectCalls(tmpl.Domain, tmpl.Steps, &deps)
		for _, g := range tmpl.Guards {
			collectCalls(tmpl.Domain, g.RecoverSteps, &deps)
			if g.Call != nil && g.Call.Action != "" {
				d := g.Call.Domain
				if d == "" {
					d = tmpl.Domain
				}
				deps = append(deps, templateKey(d, g.Call.Action))
			}
		}
		graph[key] = deps
	}

	state := make(map[string]int) // 0=unvisited, 1=visiting, 2=done
	var dfs func(node string, stack []string) error
	dfs = func(node string, stack []string) error {
		state[node] = 1
		for _, next := range graph[node] {
			if state[next] == 1 {
				return fmt.Errorf("circular template call detected: %s -> %s", strings.Join(append(stack, node), " -> "), next)
			}
			if state[next] == 0 {
				if err := dfs(next, append(stack, node)); err != nil {
					return err
				}
			}
		}
		state[node] = 2
		return nil
	}
	for k := range graph {
		if state[k] == 0 {
			if err := dfs(k, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectCalls(curDomain string, steps []Step, out *[]string) {
	for _, st := range steps {
		if len(st.With) == 0 {
			continue
		}
		switch st.Op {
		case "call":
			var p callParams
			if json.Unmarshal(st.With, &p) == nil && p.Action != "" && !strings.Contains(p.Action, "{{") {
				d := p.Domain
				if d == "" {
					d = curDomain
				}
				*out = append(*out, templateKey(d, p.Action))
			}
		case "if":
			var p ifParams
			if json.Unmarshal(st.With, &p) == nil {
				collectCalls(curDomain, p.Then, out)
				collectCalls(curDomain, p.Else, out)
			}
		case "switch":
			var p switchParams
			if json.Unmarshal(st.With, &p) == nil {
				for _, c := range p.Cases {
					collectCalls(curDomain, c.Steps, out)
				}
				collectCalls(curDomain, p.Default, out)
			}
		case "while":
			var p whileParams
			if json.Unmarshal(st.With, &p) == nil {
				collectCalls(curDomain, p.Steps, out)
			}
		case "for_each":
			var p forEachParams
			if json.Unmarshal(st.With, &p) == nil {
				collectCalls(curDomain, p.Steps, out)
			}
		case "try":
			var p tryParams
			if json.Unmarshal(st.With, &p) == nil {
				collectCalls(curDomain, p.Steps, out)
				collectCalls(curDomain, p.Catch, out)
				collectCalls(curDomain, p.Finally, out)
			}
		}
	}
}
