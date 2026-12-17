package automation

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DomainsSubdir is the dedicated subdirectory inside the templates root for domain-wide profiles.
const DomainsSubdir = "_domains"

// EffectiveTemplate combines a Template with its inherited DomainProfile settings.
type EffectiveTemplate struct {
	Template *Template
	Domain   *DomainProfile
	Guards   []Guard
	Locators map[string]Target
	Defaults DefaultsConfig
}

// Store manages automation templates and domain profiles on disk with mtime-based hot-reload.
type Store struct {
	mu           sync.RWMutex
	dir          string
	templates    map[string]*Template
	templateMods map[string]time.Time
	domains      map[string]*DomainProfile
	domainMods   map[string]time.Time
}

// RootDir returns the root directory of this playbook store.
func (s *Store) RootDir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// NewStore initializes a Store rooted at templatesDir (defaulting to ./templates/browser).
func NewStore(templatesDir string) (*Store, error) {
	if strings.TrimSpace(templatesDir) == "" {
		templatesDir = filepath.Join(".", "templates", "browser")
	}
	if err := os.MkdirAll(templatesDir, 0755); err != nil {
		return nil, fmt.Errorf("create templates dir %q: %w", templatesDir, err)
	}
	s := &Store{
		dir:          templatesDir,
		templates:    make(map[string]*Template),
		templateMods: make(map[string]time.Time),
		domains:      make(map[string]*DomainProfile),
		domainMods:   make(map[string]time.Time),
	}
	_ = s.loadAll()
	return s, nil
}

// Dir returns the root directory of the store.
func (s *Store) Dir() string { return s.dir }

func templateKey(domain, action string) string {
	return fmt.Sprintf("%s_%s", domain, action)
}

func (s *Store) loadAll() error {
	// Load domain profiles first
	domainsDir := filepath.Join(s.dir, DomainsSubdir)
	if entries, err := os.ReadDir(domainsDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			fullPath := filepath.Join(domainsDir, entry.Name())
			data, err := os.ReadFile(fullPath)
			if err != nil {
				continue
			}
			var prof DomainProfile
			if err := json.Unmarshal(data, &prof); err == nil && strings.TrimSpace(prof.Domain) != "" {
				s.domains[prof.Domain] = &prof
				if info, err := entry.Info(); err == nil {
					s.domainMods[prof.Domain] = info.ModTime()
				}
			}
		}
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		fullPath := filepath.Join(s.dir, entry.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var tmpl Template
		if err := json.Unmarshal(data, &tmpl); err == nil && strings.TrimSpace(tmpl.Domain) != "" && strings.TrimSpace(tmpl.Action) != "" {
			key := templateKey(tmpl.Domain, tmpl.Action)
			s.templates[key] = &tmpl
			if info, err := entry.Info(); err == nil {
				s.templateMods[key] = info.ModTime()
			}
		}
	}
	return nil
}

// GetTemplate retrieves a template by domain and action, hot-reloading from disk when modified.
func (s *Store) GetTemplate(domain, action string) (*Template, bool) {
	if s == nil {
		return nil, false
	}
	key := templateKey(domain, action)
	filePath := filepath.Join(s.dir, key+".json")

	if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
		s.mu.RLock()
		lastMod, hasMod := s.templateMods[key]
		cached, hasCached := s.templates[key]
		s.mu.RUnlock()
		if !hasCached || !hasMod || !info.ModTime().Equal(lastMod) {
			if data, readErr := os.ReadFile(filePath); readErr == nil {
				var tmpl Template
				if jsonErr := json.Unmarshal(data, &tmpl); jsonErr == nil && tmpl.Domain != "" && tmpl.Action != "" {
					s.mu.Lock()
					s.templates[key] = &tmpl
					s.templateMods[key] = info.ModTime()
					s.mu.Unlock()
					return &tmpl, true
				}
			}
		}
		if hasCached {
			return cached, true
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	tmpl, ok := s.templates[key]
	return tmpl, ok
}

// GetDomainProfile retrieves _domains/<domain>.json, hot-reloading from disk when modified.
func (s *Store) GetDomainProfile(domain string) (*DomainProfile, bool) {
	if s == nil || strings.TrimSpace(domain) == "" {
		return nil, false
	}
	filePath := filepath.Join(s.dir, DomainsSubdir, domain+".json")
	if info, err := os.Stat(filePath); err == nil && !info.IsDir() {
		s.mu.RLock()
		lastMod, hasMod := s.domainMods[domain]
		cached, hasCached := s.domains[domain]
		s.mu.RUnlock()
		if !hasCached || !hasMod || !info.ModTime().Equal(lastMod) {
			if data, readErr := os.ReadFile(filePath); readErr == nil {
				var prof DomainProfile
				if jsonErr := json.Unmarshal(data, &prof); jsonErr == nil && prof.Domain != "" {
					s.mu.Lock()
					s.domains[domain] = &prof
					s.domainMods[domain] = info.ModTime()
					s.mu.Unlock()
					return &prof, true
				}
			}
		}
		if hasCached {
			return cached, true
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	prof, ok := s.domains[domain]
	return prof, ok
}

// PutTemplate persists a template to memory and disk.
func (s *Store) PutTemplate(tmpl *Template) error {
	if tmpl == nil {
		return fmt.Errorf("template is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if tmpl.SchemaVersion == "" {
		tmpl.SchemaVersion = SchemaVersion
	}
	tmpl.UpdatedAt = time.Now()
	key := templateKey(tmpl.Domain, tmpl.Action)
	s.templates[key] = tmpl

	data, err := json.MarshalIndent(tmpl, "", "  ")
	if err != nil {
		return err
	}
	filePath := filepath.Join(s.dir, key+".json")
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return err
	}
	if info, err := os.Stat(filePath); err == nil {
		s.templateMods[key] = info.ModTime()
	}
	return nil
}

// PutDomainProfile persists a domain profile to memory and _domains/<domain>.json.
func (s *Store) PutDomainProfile(prof *DomainProfile) error {
	if prof == nil {
		return fmt.Errorf("domain profile is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if prof.SchemaVersion == "" {
		prof.SchemaVersion = SchemaVersion
	}
	prof.UpdatedAt = time.Now()
	s.domains[prof.Domain] = prof

	domainsDir := filepath.Join(s.dir, DomainsSubdir)
	if err := os.MkdirAll(domainsDir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(prof, "", "  ")
	if err != nil {
		return err
	}
	filePath := filepath.Join(domainsDir, prof.Domain+".json")
	if err := os.WriteFile(filePath, data, 0644); err != nil {
		return err
	}
	if info, err := os.Stat(filePath); err == nil {
		s.domainMods[prof.Domain] = info.ModTime()
	}
	return nil
}

// ResolveEffective loads a template and merges inherited DomainProfile guards, locators, and defaults.
func (s *Store) ResolveEffective(domain, action string) (*EffectiveTemplate, error) {
	tmpl, ok := s.GetTemplate(domain, action)
	if !ok || tmpl == nil {
		return nil, fmt.Errorf("template %s/%s not found", domain, action)
	}
	prof, _ := s.GetDomainProfile(domain)
	return BuildEffectiveTemplate(tmpl, prof), nil
}

// BuildEffectiveTemplate merges a Template with an optional DomainProfile (pure function, usable without disk).
func BuildEffectiveTemplate(tmpl *Template, prof *DomainProfile) *EffectiveTemplate {
	eff := &EffectiveTemplate{
		Template: tmpl,
		Domain:   prof,
		Locators: make(map[string]Target),
		Defaults: DefaultsConfig{
			StepTimeoutMs: DefaultStepTimeoutMs,
		},
	}

	// 1. Merge Defaults
	if prof != nil && prof.Defaults != nil && tmpl.InheritDomain.inheritDefaults() {
		applyDefaults(&eff.Defaults, prof.Defaults)
	}
	if tmpl.Defaults != nil {
		applyDefaults(&eff.Defaults, tmpl.Defaults)
	}

	// 2. Merge Named Locators (template overrides domain)
	if prof != nil && tmpl.InheritDomain.inheritLocators() {
		for k, v := range prof.Locators {
			eff.Locators[k] = v
		}
	}
	for k, v := range tmpl.Locators {
		eff.Locators[k] = v
	}

	// 3. Merge Guards (preserve domain order, override by name if redefined on template)
	if prof != nil && tmpl.InheritDomain.inheritGuards() {
		eff.Guards = mergeGuards(prof.Guards, tmpl.Guards)
	} else {
		eff.Guards = append([]Guard(nil), tmpl.Guards...)
	}

	return eff
}

func applyDefaults(dst, src *DefaultsConfig) {
	if src.StepTimeoutMs > 0 {
		dst.StepTimeoutMs = src.StepTimeoutMs
	}
	if src.Retry != nil {
		cp := *src.Retry
		dst.Retry = &cp
	}
	if src.CaptureOnFailure != nil {
		b := *src.CaptureOnFailure
		dst.CaptureOnFailure = &b
	}
	if src.DialogPolicy != nil {
		cp := *src.DialogPolicy
		dst.DialogPolicy = &cp
	}
}

func mergeGuards(domainGuards, templateGuards []Guard) []Guard {
	if len(domainGuards) == 0 {
		return append([]Guard(nil), templateGuards...)
	}
	if len(templateGuards) == 0 {
		return append([]Guard(nil), domainGuards...)
	}
	overrideIdx := make(map[string]int, len(domainGuards))
	merged := make([]Guard, 0, len(domainGuards)+len(templateGuards))
	for _, g := range domainGuards {
		overrideIdx[g.Name] = len(merged)
		merged = append(merged, g)
	}
	for _, g := range templateGuards {
		if idx, exists := overrideIdx[g.Name]; exists {
			merged[idx] = g
		} else {
			overrideIdx[g.Name] = len(merged)
			merged = append(merged, g)
		}
	}
	return merged
}

// HasUploadOp recursively checks whether a template (including nested control flow,
// guard recovery steps, and referenced call sub-templates) contains any upload_file step.
func (s *Store) HasUploadOp(domain, action string) bool {
	visited := make(map[string]bool)
	return s.hasUploadOpRec(domain, action, visited)
}

func (s *Store) hasUploadOpRec(domain, action string, visited map[string]bool) bool {
	key := templateKey(domain, action)
	if visited[key] {
		return false
	}
	visited[key] = true

	eff, err := s.ResolveEffective(domain, action)
	if err != nil {
		return false
	}
	if stepsContainUpload(s, domain, eff.Template.Steps, visited) {
		return true
	}
	for _, g := range eff.Guards {
		if stepsContainUpload(s, domain, g.RecoverSteps, visited) {
			return true
		}
		if g.Call != nil {
			cd := g.Call.Domain
			if cd == "" {
				cd = domain
			}
			if s.hasUploadOpRec(cd, g.Call.Action, visited) {
				return true
			}
		}
	}
	return false
}

func stepsContainUpload(s *Store, curDomain string, steps []Step, visited map[string]bool) bool {
	for _, st := range steps {
		if st.Op == "upload_file" {
			return true
		}
		if len(st.With) == 0 {
			continue
		}
		switch st.Op {
		case "if":
			var p ifParams
			if json.Unmarshal(st.With, &p) == nil {
				if stepsContainUpload(s, curDomain, p.Then, visited) || stepsContainUpload(s, curDomain, p.Else, visited) {
					return true
				}
			}
		case "switch":
			var p switchParams
			if json.Unmarshal(st.With, &p) == nil {
				for _, c := range p.Cases {
					if stepsContainUpload(s, curDomain, c.Steps, visited) {
						return true
					}
				}
				if stepsContainUpload(s, curDomain, p.Default, visited) {
					return true
				}
			}
		case "while":
			var p whileParams
			if json.Unmarshal(st.With, &p) == nil && stepsContainUpload(s, curDomain, p.Steps, visited) {
				return true
			}
		case "for_each":
			var p forEachParams
			if json.Unmarshal(st.With, &p) == nil && stepsContainUpload(s, curDomain, p.Steps, visited) {
				return true
			}
		case "try":
			var p tryParams
			if json.Unmarshal(st.With, &p) == nil {
				if stepsContainUpload(s, curDomain, p.Steps, visited) ||
					stepsContainUpload(s, curDomain, p.Catch, visited) ||
					stepsContainUpload(s, curDomain, p.Finally, visited) {
					return true
				}
			}
		case "call":
			var p callParams
			if json.Unmarshal(st.With, &p) == nil && s != nil && p.Action != "" {
				d := p.Domain
				if d == "" {
					d = curDomain
				}
				if s.hasUploadOpRec(d, p.Action, visited) {
					return true
				}
			}
		}
	}
	return false
}
