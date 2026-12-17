package automation

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// LoopFrame tracks the innermost loop's iteration variables.
type LoopFrame struct {
	Index    int
	Item     any
	ItemVar  string
	IndexVar string
}

// RunContext holds runtime inputs, mutable variables, loop stack, and metadata for one execution.
type RunContext struct {
	Domain    string
	Action    string
	Inputs    map[string]any
	Vars      map[string]any
	LoopStack []LoopFrame
}

// NewRunContext creates a RunContext initialized with domain, action, and bound inputs.
func NewRunContext(domain, action string, inputs map[string]any) *RunContext {
	in := make(map[string]any, len(inputs))
	for k, v := range inputs {
		in[k] = v
	}
	return &RunContext{
		Domain: domain,
		Action: action,
		Inputs: in,
		Vars:   make(map[string]any),
	}
}

// PushLoop pushes a loop frame onto the stack.
func (rc *RunContext) PushLoop(frame LoopFrame) {
	rc.LoopStack = append(rc.LoopStack, frame)
}

// PopLoop removes the top loop frame.
func (rc *RunContext) PopLoop() {
	if len(rc.LoopStack) > 0 {
		rc.LoopStack = rc.LoopStack[:len(rc.LoopStack)-1]
	}
}

// SetVar stores a runtime variable in Vars.
func (rc *RunContext) SetVar(name string, val any) {
	if rc.Vars == nil {
		rc.Vars = make(map[string]any)
	}
	rc.Vars[name] = val
}

// ValidateAndBindInputs validates raw caller params against template InputSpec declarations,
// fills defaults, checks types and allowed file extensions, and returns the bound inputs map.
func ValidateAndBindInputs(specs map[string]InputSpec, raw map[string]any) (map[string]any, error) {
	bound := make(map[string]any, len(raw)+len(specs))
	for k, v := range raw {
		bound[k] = v
	}
	for name, spec := range specs {
		val, exists := bound[name]
		if !exists || val == nil || isBlankString(val) {
			if spec.Default != nil {
				bound[name] = spec.Default
				val = spec.Default
				exists = true
			} else if spec.Required {
				return nil, fmt.Errorf("missing required input %q", name)
			} else {
				continue
			}
		}
		if err := validateInputType(name, spec, val); err != nil {
			return nil, err
		}
	}
	return bound, nil
}

func isBlankString(v any) bool {
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) == ""
}

func validateInputType(name string, spec InputSpec, val any) error {
	kind := strings.ToLower(strings.TrimSpace(spec.Type))
	switch kind {
	case "", "string":
		if _, ok := val.(string); !ok {
			return fmt.Errorf("input %q expects string, got %T", name, val)
		}
	case "file":
		s, ok := val.(string)
		if !ok {
			return fmt.Errorf("input %q (file) expects string path or URL, got %T", name, val)
		}
		if len(spec.AllowedExtensions) > 0 && strings.TrimSpace(s) != "" {
			lower := strings.ToLower(strings.TrimSpace(s))
			// Strip query string if URL
			if idx := strings.IndexAny(lower, "?#"); idx >= 0 {
				lower = lower[:idx]
			}
			ext := filepath.Ext(lower)
			matched := false
			for _, allowed := range spec.AllowedExtensions {
				a := strings.ToLower(strings.TrimSpace(allowed))
				if a != "" && !strings.HasPrefix(a, ".") {
					a = "." + a
				}
				if ext == a {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("input %q file extension %q is not in allowed_extensions %v", name, ext, spec.AllowedExtensions)
			}
		}
	case "number":
		switch val.(type) {
		case float64, float32, int, int64, int32, json.Number:
		default:
			return fmt.Errorf("input %q expects number, got %T", name, val)
		}
	case "boolean":
		if _, ok := val.(bool); !ok {
			return fmt.Errorf("input %q expects boolean, got %T", name, val)
		}
	case "array":
		if _, ok := val.([]any); !ok {
			if _, okStr := val.([]string); !okStr {
				return fmt.Errorf("input %q expects array, got %T", name, val)
			}
		}
	case "object":
		if _, ok := val.(map[string]any); !ok {
			return fmt.Errorf("input %q expects object, got %T", name, val)
		}
	}
	return nil
}

var exprPattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// ResolveValue evaluates a single expression or interpolates embedded {{...}} tokens inside s.
// If the entire string is a single "{{...}}" expression, the native typed value (e.g. slice, map, int)
// is preserved; otherwise all expressions are formatted as strings and interpolated.
func (rc *RunContext) ResolveValue(s string) any {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
		matches := exprPattern.FindAllStringSubmatchIndex(trimmed, -1)
		if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(trimmed) {
			expr := trimmed[matches[0][2]:matches[0][3]]
			val, _ := rc.EvalExpr(expr)
			return val
		}
	}
	return rc.InterpolateString(s)
}

// InterpolateString replaces all {{expr}} placeholders inside s with their string representations.
func (rc *RunContext) InterpolateString(s string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	return exprPattern.ReplaceAllStringFunc(s, func(match string) string {
		sub := exprPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		val, ok := rc.EvalExpr(sub[1])
		if !ok || val == nil {
			return ""
		}
		return stringifyValue(val)
	})
}

// InterpolateAny recursively interpolates strings inside slices and maps while preserving native types
// for standalone "{{expr}}" strings.
func (rc *RunContext) InterpolateAny(v any) any {
	switch tv := v.(type) {
	case string:
		return rc.ResolveValue(tv)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = rc.InterpolateAny(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			out[k] = rc.InterpolateAny(val)
		}
		return out
	default:
		return v
	}
}

// EvalExpr evaluates a path expression with optional pure pipe filters:
// e.g. "inputs.title | trim", "vars.items[0].link", "loop.item.name | default(\"untitled\")".
func (rc *RunContext) EvalExpr(raw string) (any, bool) {
	parts := splitPipes(raw)
	if len(parts) == 0 {
		return nil, false
	}
	val, ok := rc.LookupPath(strings.TrimSpace(parts[0]))
	for _, filter := range parts[1:] {
		val, ok = applyFilter(val, ok, strings.TrimSpace(filter))
	}
	return val, ok
}

// LookupPath resolves dotted & indexed paths against inputs, vars, loop, and meta namespaces.
func (rc *RunContext) LookupPath(path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, false
	}
	tokens := tokenizePath(path)
	if len(tokens) == 0 {
		return nil, false
	}

	var cur any
	var rest []pathToken
	switch tokens[0].key {
	case "inputs", "params":
		cur = rc.Inputs
		rest = tokens[1:]
	case "vars":
		cur = rc.Vars
		rest = tokens[1:]
	case "loop":
		if len(rc.LoopStack) == 0 {
			return nil, false
		}
		top := rc.LoopStack[len(rc.LoopStack)-1]
		cur = map[string]any{
			"index": top.Index,
			"item":  top.Item,
		}
		rest = tokens[1:]
	case "meta":
		cur = map[string]any{
			"domain": rc.Domain,
			"action": rc.Action,
		}
		rest = tokens[1:]
	default:
		// Allow direct lookup of named loop vars, then vars, then inputs
		if len(rc.LoopStack) > 0 {
			for i := len(rc.LoopStack) - 1; i >= 0; i-- {
				lf := rc.LoopStack[i]
				if lf.ItemVar != "" && tokens[0].key == lf.ItemVar {
					cur = lf.Item
					rest = tokens[1:]
					goto traverse
				}
				if lf.IndexVar != "" && tokens[0].key == lf.IndexVar {
					cur = lf.Index
					rest = tokens[1:]
					goto traverse
				}
			}
		}
		if v, ok := rc.Vars[tokens[0].key]; ok {
			cur = v
			rest = tokens[1:]
		} else if v, ok := rc.Inputs[tokens[0].key]; ok {
			cur = v
			rest = tokens[1:]
		} else {
			return nil, false
		}
	}

traverse:
	for _, tok := range rest {
		if cur == nil {
			return nil, false
		}
		if tok.isIndex {
			switch arr := cur.(type) {
			case []any:
				idx := tok.index
				if idx < 0 {
					idx = len(arr) + idx
				}
				if idx < 0 || idx >= len(arr) {
					return nil, false
				}
				cur = arr[idx]
			case []string:
				idx := tok.index
				if idx < 0 {
					idx = len(arr) + idx
				}
				if idx < 0 || idx >= len(arr) {
					return nil, false
				}
				cur = arr[idx]
			default:
				return nil, false
			}
			continue
		}
		switch m := cur.(type) {
		case map[string]any:
			v, ok := m[tok.key]
			if !ok {
				return nil, false
			}
			cur = v
		case map[string]string:
			v, ok := m[tok.key]
			if !ok {
				return nil, false
			}
			cur = v
		default:
			return nil, false
		}
	}
	return cur, true
}

type pathToken struct {
	key     string
	index   int
	isIndex bool
}

func tokenizePath(path string) []pathToken {
	var tokens []pathToken
	var buf strings.Builder
	flushKey := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, pathToken{key: buf.String()})
			buf.Reset()
		}
	}
	for i := 0; i < len(path); i++ {
		ch := path[i]
		switch ch {
		case '.':
			flushKey()
		case '[':
			flushKey()
			end := strings.IndexByte(path[i+1:], ']')
			if end < 0 {
				buf.WriteByte(ch)
				continue
			}
			idxStr := strings.TrimSpace(path[i+1 : i+1+end])
			if idx, err := strconv.Atoi(idxStr); err == nil {
				tokens = append(tokens, pathToken{index: idx, isIndex: true})
			} else {
				cleaned := strings.Trim(idxStr, `"'`)
				tokens = append(tokens, pathToken{key: cleaned})
			}
			i += end + 1
		default:
			buf.WriteByte(ch)
		}
	}
	flushKey()
	return tokens
}

func splitPipes(raw string) []string {
	var parts []string
	var buf strings.Builder
	var quote byte
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(raw) {
				buf.WriteByte(ch)
				i++
				buf.WriteByte(raw[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			buf.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			buf.WriteByte(ch)
			continue
		}
		if ch == '|' {
			parts = append(parts, buf.String())
			buf.Reset()
			continue
		}
		buf.WriteByte(ch)
	}
	if buf.Len() > 0 {
		parts = append(parts, buf.String())
	}
	return parts
}

func applyFilter(val any, ok bool, filter string) (any, bool) {
	lower := strings.ToLower(filter)
	switch {
	case lower == "trim":
		if !ok || val == nil {
			return "", ok
		}
		return strings.TrimSpace(stringifyValue(val)), true
	case lower == "lower":
		if !ok || val == nil {
			return "", ok
		}
		return strings.ToLower(stringifyValue(val)), true
	case lower == "upper":
		if !ok || val == nil {
			return "", ok
		}
		return strings.ToUpper(stringifyValue(val)), true
	case lower == "len":
		if !ok || val == nil {
			return 0, true
		}
		switch tv := val.(type) {
		case string:
			return len([]rune(tv)), true
		case []any:
			return len(tv), true
		case []string:
			return len(tv), true
		case map[string]any:
			return len(tv), true
		default:
			return 0, true
		}
	case lower == "json":
		b, err := json.Marshal(val)
		if err != nil {
			return "", false
		}
		return string(b), true
	case strings.HasPrefix(lower, "default(") && strings.HasSuffix(filter, ")"):
		arg := strings.TrimSpace(filter[len("default(") : len(filter)-1])
		arg = strings.Trim(arg, `"'`)
		if !ok || isValueEmpty(val) {
			return arg, true
		}
		return val, true
	default:
		return val, ok
	}
}

func isValueEmpty(val any) bool {
	if val == nil {
		return true
	}
	switch tv := val.(type) {
	case string:
		return strings.TrimSpace(tv) == ""
	case []any:
		return len(tv) == 0
	case []string:
		return len(tv) == 0
	case map[string]any:
		return len(tv) == 0
	default:
		return false
	}
}

func isValueTruthy(val any) bool {
	if val == nil {
		return false
	}
	switch tv := val.(type) {
	case bool:
		return tv
	case string:
		s := strings.ToLower(strings.TrimSpace(tv))
		return s != "" && s != "false" && s != "0" && s != "null"
	case int:
		return tv != 0
	case int64:
		return tv != 0
	case float64:
		return tv != 0
	case []any:
		return len(tv) > 0
	case []string:
		return len(tv) > 0
	case map[string]any:
		return len(tv) > 0
	default:
		return true
	}
}

func stringifyValue(v any) string {
	if v == nil {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return tv
	case bool:
		return strconv.FormatBool(tv)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	default:
		b, err := json.Marshal(tv)
		if err != nil {
			return fmt.Sprintf("%v", tv)
		}
		return string(b)
	}
}
