package server

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"browserd/internal/automation"
	"browserd/internal/recorder"
	"browserd/internal/session"
)

type preActionCapture struct {
	target        *automation.Target
	secondary     *automation.Target
	suggestedName string
	pageURL       string
}

func (s *Server) handleRecordStart(w http.ResponseWriter, req ExecuteRequest, action BrowserActionInput, profile string) {
	if s.recMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     "recorder manager not initialized",
		})
		return
	}
	pbKey := action.EffectivePlaybookKey()
	initialURL := strings.TrimSpace(action.URL)
	if initialURL == "" && s.pool != nil {
		if activeSess, err := s.pool.LookupSession(req.TaskID, profile); err == nil && activeSess != nil {
			initialURL = strings.TrimSpace(activeSess.PageURL())
		}
	}
	sess, err := s.recMgr.Start(recorder.StartOptions{
		TaskID:          req.TaskID,
		Profile:         profile,
		Domain:          action.Domain,
		InitialURL:      initialURL,
		Action:          pbKey,
		Description:     action.Description,
		SampleInputs:    action.SampleInputs,
		AutoMergeDomain: action.AutoMergeDomain,
		AutoScreenshot:  action.AutoScreenshot,
		StartPaused:     action.StartPaused,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"completed": true,
		"output": map[string]any{
			"status":       "ok",
			"action":       "record_start",
			"recording_id": sess.ID,
			"domain":       sess.Domain,
			"playbook_key": sess.Action,
			"message":      "recording session started; subsequent browser actions will be captured until record_stop",
		},
	})
}

func (s *Server) handleRecordStatus(w http.ResponseWriter, req ExecuteRequest) {
	summary := s.recMgr.Status(req.TaskID)
	writeJSON(w, http.StatusOK, map[string]any{
		"completed": true,
		"output": map[string]any{
			"status":    "ok",
			"action":    "record_status",
			"recording": summary,
		},
	})
}

func (s *Server) handleRecordStop(w http.ResponseWriter, req ExecuteRequest, action BrowserActionInput) {
	if s.recMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     "recorder manager not initialized",
		})
		return
	}
	if action.Discard {
		discarded := s.recMgr.Discard(req.TaskID)
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": true,
			"output": map[string]any{
				"status":    "ok",
				"action":    "record_stop",
				"discarded": discarded,
				"message":   "recording session discarded",
			},
		})
		return
	}

	sess, err := s.recMgr.Stop(req.TaskID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     err.Error(),
		})
		return
	}

	// Resolve target playbook store for existing domain profile merge and optional disk save.
	var store *automation.Store
	targetDir := strings.TrimSpace(action.PlaybooksDir)
	if targetDir != "" {
		st, stErr := automation.NewStore(targetDir)
		if stErr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     fmt.Sprintf("open playbooks_dir %q: %v", targetDir, stErr),
			})
			return
		}
		store = st
	} else if s.engine != nil && s.engine.Store != nil {
		store = s.engine.Store
	}

	var existingDomain *automation.DomainProfile
	if store != nil && sess.Domain != "" {
		if prof, ok := store.GetDomainProfile(sess.Domain); ok {
			existingDomain = prof
		}
	}

	stopOpts := recorder.StopOptions{
		Save:             action.Save,
		PlaybooksDir:     targetDir,
		ExtractOutputURL: action.ExtractOutputURL,
	}
	compiled, err := recorder.Compile(sess, existingDomain, stopOpts)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"completed": false,
			"error":     err.Error(),
		})
		return
	}

	// If domain was inferred during compile and we hadn't loaded existingDomain yet, re-compile with merge.
	if store != nil && existingDomain == nil && sess.AutoMergeDomain && compiled.Domain != "" {
		if prof, ok := store.GetDomainProfile(compiled.Domain); ok && prof != nil {
			if recompiled, rErr := recorder.Compile(sess, prof, stopOpts); rErr == nil {
				compiled = recompiled
			}
		}
	}

	if action.Save {
		if store == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     "save=true requires playbooks_dir or server automation store",
			})
			return
		}
		if !compiled.Valid {
			writeJSON(w, http.StatusOK, map[string]any{
				"completed": false,
				"error":     fmt.Sprintf("compiled playbook failed static validation: %s", strings.Join(compiled.ValidationErrors, "; ")),
				"output": map[string]any{
					"status":   "invalid",
					"action":   "record_stop",
					"compiled": compiled,
				},
			})
			return
		}
		if compiled.DomainProfile != nil {
			if err := store.PutDomainProfile(compiled.DomainProfile); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"completed": false,
					"error":     fmt.Sprintf("save domain profile: %v", err),
				})
				return
			}
			compiled.SavedDomainPath = filepath.Join(store.RootDir(), automation.DomainsSubdir, compiled.Domain+".json")
		}
		if compiled.Template != nil {
			if err := store.PutTemplate(compiled.Template); err != nil {
				writeJSON(w, http.StatusOK, map[string]any{
					"completed": false,
					"error":     fmt.Sprintf("save template: %v", err),
				})
				return
			}
			compiled.SavedTemplatePath = filepath.Join(store.RootDir(), fmt.Sprintf("%s_%s.json", compiled.Domain, compiled.Action))
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"completed": true,
		"output": map[string]any{
			"status":              "ok",
			"action":              "record_stop",
			"domain":              compiled.Domain,
			"playbook_key":        compiled.Action,
			"valid":               compiled.Valid,
			"validation_errors":   compiled.ValidationErrors,
			"parameter_bindings":  compiled.ParameterBindings,
			"saved_template_path": compiled.SavedTemplatePath,
			"saved_domain_path":   compiled.SavedDomainPath,
			"template":            compiled.Template,
			"domain_profile":      compiled.DomainProfile,
			"trace":               compiled.Trace,
		},
	})
}

func (s *Server) capturePreAction(ctx context.Context, sess *session.Session, action BrowserActionInput) *preActionCapture {
	if sess == nil {
		return nil
	}
	cap := &preActionCapture{
		pageURL: sess.PageURL(),
	}
	switch action.Action {
	case "click", "hover", "type", "paste", "select_option", "check", "upload_file", "wait_for_selector", "scroll", "submit":
		cap.target, cap.suggestedName = sess.ProbeTarget(ctx, action.Ref, action.Selector, action.Frame, action.TargetX, action.TargetY, action.TargetW, action.TargetH)
	case "extract":
		if strings.TrimSpace(action.OutputKey) != "" && (action.Ref > 0 || strings.TrimSpace(action.Selector) != "") {
			cap.target, cap.suggestedName = sess.ProbeTarget(ctx, action.Ref, action.Selector, action.Frame, 0, 0, 0, 0)
		}
	case "drag_drop":
		cap.target, cap.suggestedName = sess.ProbeTarget(ctx, 0, action.FromSelector, action.Frame, 0, 0, 0, 0)
		cap.secondary, _ = sess.ProbeTarget(ctx, 0, action.ToSelector, action.Frame, 0, 0, 0, 0)
	}
	return cap
}

func (s *Server) finishRecordAction(ctx context.Context, taskID string, sess *session.Session, action BrowserActionInput, pre *preActionCapture) {
	if s.recMgr == nil || !s.recMgr.IsRecording(taskID) {
		return
	}
	evt := recorder.RecordedEvent{
		Action:    action.Action,
		ParamName: strings.TrimSpace(action.ParamName),
		Options:   make(map[string]any),
	}
	if pre != nil {
		evt.URL = pre.pageURL
		evt.Target = pre.target
		evt.Secondary = pre.secondary
		evt.SuggestedName = pre.suggestedName
	}
	if sess != nil {
		if cur := sess.PageURL(); cur != "" {
			evt.URL = cur
		}
	}

	switch action.Action {
	case "navigate":
		evt.InputValue = action.URL
		if action.WaitMs > 0 {
			evt.Options["wait_ms"] = action.WaitMs
		}
		if evt.URL == "" {
			evt.URL = action.URL
		}
	case "reload", "go_back", "go_forward":
		if action.WaitUntil != "" {
			evt.Options["wait_until"] = action.WaitUntil
		}
		if action.WaitMs > 0 {
			evt.Options["wait_ms"] = action.WaitMs
		}
		if action.IgnoreCache {
			evt.Options["ignore_cache"] = true
		}
	case "click":
		if action.Button != "" {
			evt.Options["button"] = action.Button
		}
		if action.ClickCount > 1 {
			evt.Options["click_count"] = action.ClickCount
		}
		if action.Human != nil {
			evt.Options["human"] = *action.Human
		}
	case "type":
		if action.Text != "" {
			evt.InputValue = action.Text
		} else if strings.TrimSpace(action.FilePath) != "" {
			evt.InputValue = action.FilePath
			evt.FromFile = true
		}
		if action.ClearFirst {
			evt.Options["clear_first"] = true
		}
		if action.Mode != "" {
			evt.Options["mode"] = action.Mode
		}
	case "paste":
		if strings.TrimSpace(action.FilePath) != "" {
			evt.InputValue = strings.TrimSpace(action.FilePath)
			evt.FromFile = true
		} else if action.HTML != "" {
			evt.InputValue = action.HTML
			evt.Options["is_html"] = true
		} else if action.Text != "" {
			evt.InputValue = action.Text
		}
		if action.ClearFirst {
			evt.Options["clear_first"] = true
		}
	case "press_key":
		key := strings.TrimSpace(action.Key)
		if key == "" {
			key = strings.TrimSpace(action.Text)
		}
		evt.InputValue = key
		if action.Repeat > 1 {
			evt.Options["repeat"] = action.Repeat
		}
	case "select_option":
		if action.Value != "" {
			evt.Options["value"] = action.Value
		} else if action.Label != "" {
			evt.Options["label"] = action.Label
		} else if action.Index != nil {
			evt.Options["index"] = *action.Index
		} else if action.Text != "" {
			evt.Options["value"] = action.Text
		}
	case "check":
		if action.Checked != nil {
			evt.Options["checked"] = *action.Checked
		}
	case "upload_file":
		if len(action.FilePaths) > 0 {
			evt.InputValues = append([]string(nil), action.FilePaths...)
		} else if action.FilePath != "" {
			evt.InputValue = action.FilePath
			evt.InputValues = []string{action.FilePath}
		}
	case "scroll":
		if action.To != "" {
			evt.Options["to"] = action.To
		}
		if action.DeltaX != 0 {
			evt.Options["delta_x"] = action.DeltaX
		}
		if action.DeltaY != 0 {
			evt.Options["delta_y"] = action.DeltaY
		}
	case "drag_drop":
		if action.Steps > 0 {
			evt.Options["steps"] = action.Steps
		}
	case "wait_for_selector":
		if action.State != "" {
			evt.Options["state"] = action.State
		}
		if action.WaitMs > 0 {
			evt.Options["wait_ms"] = action.WaitMs
		}
	case "tab":
		switch strings.ToLower(strings.TrimSpace(action.Op)) {
		case "new":
			evt.Action = "tab_new"
			evt.InputValue = action.URL
			if action.Alias != "" {
				evt.Options["alias"] = action.Alias
			}
		case "switch":
			evt.Action = "tab_switch"
			if action.Alias != "" {
				evt.Options["alias"] = action.Alias
			}
			if action.Index != nil {
				evt.Options["index"] = *action.Index
			}
			if action.URLContains != "" {
				evt.Options["url_contains"] = action.URLContains
			}
			if action.TitleContains != "" {
				evt.Options["title_contains"] = action.TitleContains
			}
			if action.Latest {
				evt.Options["latest"] = true
			}
			if action.Main {
				evt.Options["main"] = true
			}
		case "close":
			evt.Action = "tab_close"
			if action.Alias != "" {
				evt.Options["alias"] = action.Alias
			}
		}
	case "frame_switch":
		if action.Selector != "" {
			evt.Options["selector"] = action.Selector
		}
		if action.URLContains != "" {
			evt.Options["url_contains"] = action.URLContains
		}
		if action.Main {
			evt.Options["main"] = true
		}
	case "dialog_policy":
		if action.DialogAction != "" {
			evt.Options["dialog_action"] = action.DialogAction
		}
		if action.PromptText != "" {
			evt.Options["prompt_text"] = action.PromptText
		}
	case "submit", "hover":
		// Target already captured in pre
	case "extract":
		outKey := strings.TrimSpace(action.OutputKey)
		if outKey == "" {
			return // Read-only observation without output_key is not recorded
		}
		evt.Options["output_key"] = outKey
		if src := strings.TrimSpace(action.Source); src != "" {
			evt.Options["source"] = src
		}
		if attr := strings.TrimSpace(action.Attribute); attr != "" {
			evt.Options["attr"] = attr
		}
		if rx := strings.TrimSpace(action.Regex); rx != "" {
			evt.Options["regex"] = rx
		}
	default:
		// Read-only or non-recordable action
		return
	}

	if len(evt.Options) == 0 {
		evt.Options = nil
	}
	s.recMgr.Record(taskID, evt)
}
