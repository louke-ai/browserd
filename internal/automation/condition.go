package automation

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// ValidConditionTypes lists every supported atomic condition type.
var ValidConditionTypes = map[string]bool{
	"exists":         true,
	"attached":       true,
	"visible":        true,
	"hidden":         true,
	"enabled":        true,
	"disabled":       true,
	"checked":        true,
	"count_gte":      true,
	"count_eq":       true,
	"url_contains":   true,
	"url_matches":    true,
	"title_contains": true,
	"text_contains":  true,
	"cookie_exists":  true,
	"cookie_equals":  true,
	"storage_exists": true,
	"storage_equals": true,
	"tab_count_gte":  true,
	"var_equals":     true,
	"var_contains":   true,
	"var_empty":      true,
	"var_truthy":     true,
	"var_defined":    true,
}

// EvaluateCondition evaluates a ConditionExpr AST against runtime state and the live Driver.
func EvaluateCondition(ctx context.Context, rt *Runtime, expr *ConditionExpr) (bool, error) {
	if expr == nil || expr.IsEmpty() {
		return true, nil
	}

	var matched bool
	var err error

	switch {
	case len(expr.All) > 0:
		matched = true
		for i := range expr.All {
			ok, e := EvaluateCondition(ctx, rt, &expr.All[i])
			if e != nil {
				return false, e
			}
			if !ok {
				matched = false
				break
			}
		}
	case len(expr.Any) > 0:
		matched = false
		for i := range expr.Any {
			ok, e := EvaluateCondition(ctx, rt, &expr.Any[i])
			if e != nil {
				return false, e
			}
			if ok {
				matched = true
				break
			}
		}
	case expr.Not != nil:
		ok, e := EvaluateCondition(ctx, rt, expr.Not)
		if e != nil {
			return false, e
		}
		matched = !ok
	default:
		matched, err = evalAtomicCondition(ctx, rt, expr)
		if err != nil {
			return false, err
		}
	}

	if expr.Negate {
		matched = !matched
	}
	return matched, nil
}

func evalAtomicCondition(ctx context.Context, rt *Runtime, c *ConditionExpr) (bool, error) {
	kind := strings.ToLower(strings.TrimSpace(c.Type))
	val := rt.RC.InterpolateString(c.Value)
	name := rt.RC.InterpolateString(c.Name)

	switch kind {
	case "exists", "attached", "visible", "hidden", "enabled", "disabled", "checked":
		locs, frame, err := rt.ResolveTarget(c.Target)
		if err != nil {
			return false, err
		}
		// For "hidden", all candidate locators must be hidden; for positive states, any match succeeds.
		if kind == "hidden" {
			for _, loc := range locs {
				ok, e := rt.Driver.CheckLocatorState(ctx, loc, frame, kind)
				if e != nil {
					return false, e
				}
				if !ok {
					return false, nil
				}
			}
			return true, nil
		}
		for _, loc := range locs {
			ok, e := rt.Driver.CheckLocatorState(ctx, loc, frame, kind)
			if e != nil {
				return false, e
			}
			if ok {
				return true, nil
			}
		}
		return false, nil

	case "count_gte", "count_eq":
		locs, frame, err := rt.ResolveTarget(c.Target)
		if err != nil {
			return false, err
		}
		maxCount := 0
		for _, loc := range locs {
			cnt, e := rt.Driver.CountLocator(ctx, loc, frame)
			if e != nil {
				return false, e
			}
			if cnt > maxCount {
				maxCount = cnt
			}
		}
		if kind == "count_gte" {
			return maxCount >= c.Count, nil
		}
		return maxCount == c.Count, nil

	case "url_contains":
		u, err := rt.Driver.CurrentURL(ctx)
		if err != nil {
			return false, err
		}
		return strings.Contains(u, val), nil

	case "url_matches":
		u, err := rt.Driver.CurrentURL(ctx)
		if err != nil {
			return false, err
		}
		re, err := regexp.Compile(val)
		if err != nil {
			return false, fmt.Errorf("invalid url_matches regex %q: %w", val, err)
		}
		return re.MatchString(u), nil

	case "title_contains":
		title, err := rt.Driver.PageTitle(ctx)
		if err != nil {
			return false, err
		}
		return strings.Contains(title, val), nil

	case "text_contains":
		if c.Target == nil || c.Target.IsEmpty() {
			text, err := rt.Driver.ExtractScalar(ctx, nil, "", "text", "")
			if err != nil {
				return false, err
			}
			return strings.Contains(text, val), nil
		}
		locs, frame, err := rt.ResolveTarget(c.Target)
		if err != nil {
			return false, err
		}
		for _, loc := range locs {
			text, e := rt.Driver.ExtractScalar(ctx, &loc, frame, "text", "")
			if e != nil {
				continue
			}
			if strings.Contains(text, val) {
				return true, nil
			}
		}
		return false, nil

	case "cookie_exists", "cookie_equals":
		cookies, err := rt.Driver.GetCookies(ctx, nil)
		if err != nil {
			return false, err
		}
		wantDomain := strings.ToLower(strings.TrimSpace(rt.RC.InterpolateString(c.Domain)))
		for _, ck := range cookies {
			if ck.Name != name {
				continue
			}
			if wantDomain != "" && !strings.Contains(strings.ToLower(ck.Domain), wantDomain) {
				continue
			}
			if kind == "cookie_exists" {
				return true, nil
			}
			if ck.Value == val {
				return true, nil
			}
		}
		return false, nil

	case "storage_exists", "storage_equals":
		area := strings.TrimSpace(c.Storage)
		if area == "" {
			area = "local"
		}
		got, exists, err := rt.Driver.GetStorageItem(ctx, area, name)
		if err != nil {
			return false, err
		}
		if kind == "storage_exists" {
			return exists, nil
		}
		return exists && got == val, nil

	case "tab_count_gte":
		return rt.Driver.TabCount() >= c.Count, nil

	case "var_equals":
		got, ok := rt.RC.LookupPath(c.Var)
		if !ok {
			return false, nil
		}
		return stringifyValue(got) == val, nil

	case "var_contains":
		got, ok := rt.RC.LookupPath(c.Var)
		if !ok {
			return false, nil
		}
		return strings.Contains(stringifyValue(got), val), nil

	case "var_empty":
		got, ok := rt.RC.LookupPath(c.Var)
		if !ok {
			return true, nil
		}
		return isValueEmpty(got), nil

	case "var_truthy":
		got, ok := rt.RC.LookupPath(c.Var)
		if !ok {
			return false, nil
		}
		return isValueTruthy(got), nil

	case "var_defined":
		got, ok := rt.RC.LookupPath(c.Var)
		return ok && got != nil, nil

	default:
		return false, fmt.Errorf("unsupported condition type %q", c.Type)
	}
}
