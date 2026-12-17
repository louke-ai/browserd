package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"browserd/internal/automation"
)

const (
	backupsSubdir    = ".backups"
	maxBackupsPerKey = 10
)

// PlaybookPatchOp represents one surgical modification to an existing Playbook v1.0 template or domain profile.
type PlaybookPatchOp struct {
	Op           string                  `json:"op"`
	Scope        string                  `json:"scope,omitempty"`          // "template" | "domain" (for locators & guards)
	Name         string                  `json:"name,omitempty"`           // input name, locator name, or guard name
	Input        *automation.InputSpec   `json:"input,omitempty"`          // for upsert_input
	Target       *automation.Target      `json:"target,omitempty"`         // for upsert_locator
	Position     string                  `json:"position,omitempty"`       // "before" | "after" | "start" | "end" (for insert_step)
	AnchorStepID string                  `json:"anchor_step_id,omitempty"` // for insert_step before/after
	StepID       string                  `json:"step_id,omitempty"`        // for replace_step, update_step, remove_step
	Step         *automation.Step        `json:"step,omitempty"`           // for insert_step, replace_step
	Patch        *StepPatchFields        `json:"patch,omitempty"`          // for update_step
	Guard        *automation.Guard          `json:"guard,omitempty"`       // for upsert_guard
	Defaults     *automation.DefaultsConfig `json:"defaults,omitempty"`    // for set_defaults
	Description  string                     `json:"description,omitempty"` // for set_description
	Outputs      map[string]any             `json:"outputs,omitempty"`     // for set_outputs
}

// StepPatchFields holds partial field overrides for update_step.
type StepPatchFields struct {
	Desc       *string                   `json:"desc,omitempty"`
	When       *automation.ConditionExpr `json:"when,omitempty"`
	ClearWhen  bool                      `json:"clear_when,omitempty"`
	TimeoutMs  *int                      `json:"timeout_ms,omitempty"`
	Retry      *automation.RetryPolicy   `json:"retry,omitempty"`
	OnError    *string                   `json:"on_error,omitempty"`
	SkipGuards *bool                     `json:"skip_guards,omitempty"`
	With       json.RawMessage           `json:"with,omitempty"`
}

func (s *Server) resolvePlaybookStore(playbooksDir string) (*automation.Store, error) {
	dir := strings.TrimSpace(playbooksDir)
	if dir != "" {
		return automation.NewStore(dir)
	}
	if s.engine != nil && s.engine.Store != nil {
		return s.engine.Store, nil
	}
	return automation.NewStore("")
}

func (s *Server) handleGetPlaybook(w http.ResponseWriter, action BrowserActionInput) {
	domain := strings.TrimSpace(action.Domain)
	pbKey := action.EffectivePlaybookKey()
	if domain == "" || pbKey == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     "get_playbook requires non-empty domain and playbook_key",
		})
		return
	}

	store, err := s.resolvePlaybookStore(action.PlaybooksDir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     fmt.Sprintf("open playbook store: %v", err),
		})
		return
	}

	tmpl, found := store.GetTemplate(domain, pbKey)
	if !found || tmpl == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     fmt.Sprintf("playbook not found: %s_%s.json", domain, pbKey),
		})
		return
	}

	includeDomain := true
	if action.IncludeDomain != nil {
		includeDomain = *action.IncludeDomain
	}

	var prof *automation.DomainProfile
	if p, ok := store.GetDomainProfile(domain); ok && p != nil {
		prof = p
	}

	reg := automation.DefaultRegistry()
	var validationErrors []string
	if prof != nil {
		if err := automation.ValidateDomainProfile(prof, reg); err != nil {
			validationErrors = append(validationErrors, err.Error())
		}
	}
	if err := automation.ValidateTemplate(tmpl, prof, reg); err != nil {
		validationErrors = append(validationErrors, err.Error())
	}

	out := map[string]any{
		"status":            "ok",
		"action":            "get_playbook",
		"domain":            domain,
		"playbook_key":      pbKey,
		"template_path":     filepath.Join(store.RootDir(), fmt.Sprintf("%s_%s.json", domain, pbKey)),
		"domain_path":       filepath.Join(store.RootDir(), automation.DomainsSubdir, domain+".json"),
		"template":          tmpl,
		"valid":             len(validationErrors) == 0,
		"validation_errors": validationErrors,
	}
	if includeDomain && prof != nil {
		out["domain_profile"] = prof
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"completed": true,
		"output":    out,
	})
}

func (s *Server) handlePatchPlaybook(w http.ResponseWriter, action BrowserActionInput) {
	domain := strings.TrimSpace(action.Domain)
	pbKey := action.EffectivePlaybookKey()
	if domain == "" || pbKey == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     "patch_playbook requires non-empty domain and playbook_key",
		})
		return
	}
	if len(action.Ops) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     "patch_playbook requires non-empty ops array",
		})
		return
	}

	store, err := s.resolvePlaybookStore(action.PlaybooksDir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     fmt.Sprintf("open playbook store: %v", err),
		})
		return
	}

	origTmpl, found := store.GetTemplate(domain, pbKey)
	if !found || origTmpl == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     fmt.Sprintf("playbook not found: %s_%s.json", domain, pbKey),
		})
		return
	}

	var tmpl automation.Template
	if err := deepCloneJSON(origTmpl, &tmpl); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     fmt.Sprintf("clone template: %v", err),
		})
		return
	}

	var prof *automation.DomainProfile
	domainModified := false
	if origProf, ok := store.GetDomainProfile(domain); ok && origProf != nil {
		var clonedProf automation.DomainProfile
		if err := deepCloneJSON(origProf, &clonedProf); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     fmt.Sprintf("clone domain profile: %v", err),
			})
			return
		}
		prof = &clonedProf
	}

	for i, op := range action.Ops {
		touchedDomain, opErr := applyPlaybookPatchOp(&tmpl, &prof, domain, op)
		if opErr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     fmt.Sprintf("ops[%d] (%s): %v", i, op.Op, opErr),
			})
			return
		}
		if touchedDomain {
			domainModified = true
		}
	}

	now := time.Now().UTC()
	tmpl.Version++
	if tmpl.Version < 1 {
		tmpl.Version = 1
	}
	tmpl.UpdatedAt = now
	if domainModified && prof != nil {
		prof.Version++
		if prof.Version < 1 {
			prof.Version = 1
		}
		prof.UpdatedAt = now
	}

	// Mandatory static validation before touching disk.
	reg := automation.DefaultRegistry()
	var validationErrors []string
	if prof != nil {
		if err := automation.ValidateDomainProfile(prof, reg); err != nil {
			validationErrors = append(validationErrors, err.Error())
		}
	}
	if err := automation.ValidateTemplate(&tmpl, prof, reg); err != nil {
		validationErrors = append(validationErrors, err.Error())
	}

	tmplPath := filepath.Join(store.RootDir(), fmt.Sprintf("%s_%s.json", domain, pbKey))
	domainPath := filepath.Join(store.RootDir(), automation.DomainsSubdir, domain+".json")

	if len(validationErrors) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": true,
			"output": map[string]any{
				"status":            "invalid",
				"action":            "patch_playbook",
				"domain":            domain,
				"playbook_key":      pbKey,
				"valid":             false,
				"dry_run":           action.DryRun,
				"applied_ops_count": len(action.Ops),
				"validation_errors": validationErrors,
			},
		})
		return
	}

	var backupPaths []string
	var savedTmplPath, savedDomainPath string
	if !action.DryRun {
		if bp, bErr := backupPlaybookFile(store.RootDir(), tmplPath, fmt.Sprintf("%s_%s", domain, pbKey)); bErr == nil && bp != "" {
			backupPaths = append(backupPaths, bp)
		}
		if domainModified && prof != nil {
			if bp, bErr := backupPlaybookFile(store.RootDir(), domainPath, "_domain_"+domain); bErr == nil && bp != "" {
				backupPaths = append(backupPaths, bp)
			}
			if err := store.PutDomainProfile(prof); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"completed": false,
					"error":     fmt.Sprintf("save domain profile: %v", err),
				})
				return
			}
			savedDomainPath = domainPath
		}
		if err := store.PutTemplate(&tmpl); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     fmt.Sprintf("save template: %v", err),
			})
			return
		}
		savedTmplPath = tmplPath
	}

	stepIDs := make([]string, 0, len(tmpl.Steps))
	for _, st := range tmpl.Steps {
		stepIDs = append(stepIDs, st.ID)
	}
	inputNames := make([]string, 0, len(tmpl.Inputs))
	for k := range tmpl.Inputs {
		inputNames = append(inputNames, k)
	}
	sort.Strings(inputNames)

	writeJSON(w, http.StatusOK, map[string]any{
		"completed": true,
		"output": map[string]any{
			"status":              "ok",
			"action":              "patch_playbook",
			"domain":              domain,
			"playbook_key":        pbKey,
			"valid":               true,
			"dry_run":             action.DryRun,
			"version":             tmpl.Version,
			"applied_ops_count":   len(action.Ops),
			"saved_template_path": savedTmplPath,
			"saved_domain_path":   savedDomainPath,
			"backup_paths":        backupPaths,
			"input_names":         inputNames,
			"step_ids":            stepIDs,
		},
	})
}

func applyPlaybookPatchOp(tmpl *automation.Template, profPtr **automation.DomainProfile, domain string, op PlaybookPatchOp) (bool, error) {
	ensureDomain := func() *automation.DomainProfile {
		if *profPtr == nil {
			*profPtr = &automation.DomainProfile{
				SchemaVersion: automation.SchemaVersion,
				Domain:        domain,
				Version:       1,
				Locators:      make(map[string]automation.Target),
			}
		}
		return *profPtr
	}

	switch strings.ToLower(strings.TrimSpace(op.Op)) {
	case "upsert_input":
		name := strings.TrimSpace(op.Name)
		if name == "" || op.Input == nil {
			return false, fmt.Errorf("upsert_input requires name and input")
		}
		if tmpl.Inputs == nil {
			tmpl.Inputs = make(map[string]automation.InputSpec)
		}
		tmpl.Inputs[name] = *op.Input
		return false, nil

	case "remove_input":
		name := strings.TrimSpace(op.Name)
		if name == "" {
			return false, fmt.Errorf("remove_input requires name")
		}
		delete(tmpl.Inputs, name)
		return false, nil

	case "upsert_locator":
		name := strings.TrimSpace(op.Name)
		if name == "" || op.Target == nil || op.Target.IsEmpty() {
			return false, fmt.Errorf("upsert_locator requires non-empty name and target")
		}
		if strings.EqualFold(strings.TrimSpace(op.Scope), "domain") {
			prof := ensureDomain()
			if prof.Locators == nil {
				prof.Locators = make(map[string]automation.Target)
			}
			prof.Locators[name] = *op.Target
			return true, nil
		}
		if tmpl.Locators == nil {
			tmpl.Locators = make(map[string]automation.Target)
		}
		tmpl.Locators[name] = *op.Target
		return false, nil

	case "remove_locator":
		name := strings.TrimSpace(op.Name)
		if name == "" {
			return false, fmt.Errorf("remove_locator requires name")
		}
		if strings.EqualFold(strings.TrimSpace(op.Scope), "domain") {
			if *profPtr != nil {
				delete((*profPtr).Locators, name)
				return true, nil
			}
			return false, nil
		}
		delete(tmpl.Locators, name)
		return false, nil

	case "insert_step":
		if op.Step == nil || strings.TrimSpace(op.Step.ID) == "" || strings.TrimSpace(op.Step.Op) == "" {
			return false, fmt.Errorf("insert_step requires step with non-empty id and op")
		}
		pos := strings.ToLower(strings.TrimSpace(op.Position))
		if pos == "" {
			pos = "end"
		}
		switch pos {
		case "start":
			tmpl.Steps = append([]automation.Step{*op.Step}, tmpl.Steps...)
		case "end":
			tmpl.Steps = append(tmpl.Steps, *op.Step)
		case "before", "after":
			anchor := strings.TrimSpace(op.AnchorStepID)
			idx := findStepIndex(tmpl.Steps, anchor)
			if idx < 0 {
				return false, fmt.Errorf("anchor_step_id %q not found", anchor)
			}
			insertAt := idx
			if pos == "after" {
				insertAt = idx + 1
			}
			tmpl.Steps = append(tmpl.Steps, automation.Step{})
			copy(tmpl.Steps[insertAt+1:], tmpl.Steps[insertAt:])
			tmpl.Steps[insertAt] = *op.Step
		default:
			return false, fmt.Errorf("unsupported insert_step position %q", op.Position)
		}
		return false, nil

	case "replace_step":
		sid := strings.TrimSpace(op.StepID)
		if sid == "" && op.Step != nil {
			sid = strings.TrimSpace(op.Step.ID)
		}
		if sid == "" || op.Step == nil {
			return false, fmt.Errorf("replace_step requires step_id and step")
		}
		idx := findStepIndex(tmpl.Steps, sid)
		if idx < 0 {
			return false, fmt.Errorf("step_id %q not found", sid)
		}
		tmpl.Steps[idx] = *op.Step
		return false, nil

	case "update_step":
		sid := strings.TrimSpace(op.StepID)
		if sid == "" || op.Patch == nil {
			return false, fmt.Errorf("update_step requires step_id and patch")
		}
		idx := findStepIndex(tmpl.Steps, sid)
		if idx < 0 {
			return false, fmt.Errorf("step_id %q not found", sid)
		}
		st := &tmpl.Steps[idx]
		if op.Patch.Desc != nil {
			st.Desc = *op.Patch.Desc
		}
		if op.Patch.ClearWhen {
			st.When = nil
		} else if op.Patch.When != nil {
			st.When = op.Patch.When
		}
		if op.Patch.TimeoutMs != nil {
			st.TimeoutMs = *op.Patch.TimeoutMs
		}
		if op.Patch.Retry != nil {
			st.Retry = op.Patch.Retry
		}
		if op.Patch.OnError != nil {
			st.OnError = *op.Patch.OnError
		}
		if op.Patch.SkipGuards != nil {
			st.SkipGuards = *op.Patch.SkipGuards
		}
		if len(op.Patch.With) > 0 {
			st.With = op.Patch.With
		}
		return false, nil

	case "remove_step":
		sid := strings.TrimSpace(op.StepID)
		if sid == "" {
			return false, fmt.Errorf("remove_step requires step_id")
		}
		idx := findStepIndex(tmpl.Steps, sid)
		if idx < 0 {
			return false, fmt.Errorf("step_id %q not found", sid)
		}
		tmpl.Steps = append(tmpl.Steps[:idx], tmpl.Steps[idx+1:]...)
		return false, nil

	case "upsert_guard":
		if op.Guard == nil || strings.TrimSpace(op.Guard.Name) == "" {
			return false, fmt.Errorf("upsert_guard requires guard with non-empty name")
		}
		if strings.EqualFold(strings.TrimSpace(op.Scope), "domain") {
			prof := ensureDomain()
			prof.Guards = upsertGuardSlice(prof.Guards, *op.Guard)
			return true, nil
		}
		tmpl.Guards = upsertGuardSlice(tmpl.Guards, *op.Guard)
		return false, nil

	case "remove_guard":
		name := strings.TrimSpace(op.Name)
		if name == "" {
			return false, fmt.Errorf("remove_guard requires name")
		}
		if strings.EqualFold(strings.TrimSpace(op.Scope), "domain") {
			if *profPtr != nil {
				(*profPtr).Guards = removeGuardSlice((*profPtr).Guards, name)
				return true, nil
			}
			return false, nil
		}
		tmpl.Guards = removeGuardSlice(tmpl.Guards, name)
		return false, nil

	case "set_defaults":
		if strings.EqualFold(strings.TrimSpace(op.Scope), "domain") {
			prof := ensureDomain()
			prof.Defaults = op.Defaults
			return true, nil
		}
		tmpl.Defaults = op.Defaults
		return false, nil

	case "set_description":
		tmpl.Description = op.Description
		return false, nil

	case "set_outputs":
		if op.Outputs == nil {
			tmpl.Outputs = nil
		} else {
			tmpl.Outputs = op.Outputs
		}
		return false, nil

	default:
		return false, fmt.Errorf("unsupported patch op %q", op.Op)
	}
}

func findStepIndex(steps []automation.Step, id string) int {
	for i, s := range steps {
		if s.ID == id {
			return i
		}
	}
	return -1
}

func upsertGuardSlice(guards []automation.Guard, g automation.Guard) []automation.Guard {
	for i := range guards {
		if guards[i].Name == g.Name {
			guards[i] = g
			return guards
		}
	}
	return append(guards, g)
}

func removeGuardSlice(guards []automation.Guard, name string) []automation.Guard {
	out := make([]automation.Guard, 0, len(guards))
	for _, g := range guards {
		if g.Name != name {
			out = append(out, g)
		}
	}
	return out
}

func deepCloneJSON(src any, dst any) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func backupPlaybookFile(rootDir, srcPath, keyPrefix string) (string, error) {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	backupDir := filepath.Join(rootDir, backupsSubdir)
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return "", err
	}
	ts := time.Now().UTC().Format("20060102-150405.000")
	dstName := fmt.Sprintf("%s.%s.json", keyPrefix, ts)
	dstPath := filepath.Join(backupDir, dstName)
	if err := os.WriteFile(dstPath, data, 0644); err != nil {
		return "", err
	}
	pruneOldBackups(backupDir, keyPrefix+".", maxBackupsPerKey)
	return dstPath, nil
}

func pruneOldBackups(backupDir, prefix string, keep int) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return
	}
	var matching []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".json") {
			matching = append(matching, e.Name())
		}
	}
	if len(matching) <= keep {
		return
	}
	sort.Strings(matching)
	for _, old := range matching[:len(matching)-keep] {
		_ = os.Remove(filepath.Join(backupDir, old))
	}
}
