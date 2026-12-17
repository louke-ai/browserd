package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"browserd/internal/automation"
	"browserd/internal/session"
)

// parseSelectorLocator converts a single-step RPC selector string into an automation.Locator.
// Supports optional domain-agnostic prefixes:
//   - "text==<exact>" -> exact visible text match
//   - "text=<substr>" -> substring visible text match
//   - "xpath=<expr>" or "//..." or "(//..." -> XPath query
//   - "css=<expr>" or any other string -> CSS selector
func parseSelectorLocator(raw string) automation.Locator {
	s := strings.TrimSpace(raw)
	if s == "" {
		return automation.Locator{}
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "text=="):
		return automation.Locator{
			Text:  strings.TrimSpace(s[len("text=="):]),
			Exact: true,
		}
	case strings.HasPrefix(lower, "text="):
		return automation.Locator{
			Text:  strings.TrimSpace(s[len("text="):]),
			Exact: false,
		}
	case strings.HasPrefix(lower, "xpath="):
		return automation.Locator{
			XPath: strings.TrimSpace(s[len("xpath="):]),
		}
	case strings.HasPrefix(s, "//") || strings.HasPrefix(s, "(//"):
		return automation.Locator{
			XPath: s,
		}
	case strings.HasPrefix(lower, "css="):
		return automation.Locator{
			CSS: strings.TrimSpace(s[len("css="):]),
		}
	default:
		return automation.Locator{
			CSS: s,
		}
	}
}

// resolveActionLocator resolves a target locator from either action.Selector or action.Ref.
func resolveActionLocator(ctx context.Context, sess *session.Session, ref int, selector, frame string) (automation.Locator, error) {
	if strings.TrimSpace(selector) != "" {
		loc := parseSelectorLocator(selector)
		if loc.Strategy() != "" {
			return loc, nil
		}
	}
	if ref > 0 {
		return sess.ResolveRefDOMLocator(ctx, ref, frame)
	}
	return automation.Locator{}, fmt.Errorf("action requires 'selector' or 'ref'")
}

func waitForLocator(ctx context.Context, sess *session.Session, loc automation.Locator, frame, state string, timeout time.Duration) error {
	if loc.Strategy() == "" {
		return fmt.Errorf("wait_for_selector requires a valid selector")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	st := strings.ToLower(strings.TrimSpace(state))
	if st == "" {
		st = "visible"
	}
	if st == "exists" {
		st = "attached"
	} else if st == "detached" {
		st = "hidden"
	}

	deadline := time.Now().Add(timeout)
	for {
		ok, err := sess.CheckLocatorState(ctx, loc, frame, st)
		if err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("wait_for_selector timed out after %v: %w", timeout, err)
			}
			return fmt.Errorf("wait_for_selector timed out after %v waiting for %s=%q to be %s", timeout, loc.Strategy(), selectorDisplay(loc), state)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func assertLocator(ctx context.Context, sess *session.Session, assertType string, loc automation.Locator, frame, expected string) error {
	kind := strings.ToLower(strings.TrimSpace(assertType))
	if kind == "" {
		if expected != "" && loc.Strategy() == "" {
			kind = "text_contains"
		} else {
			kind = "exists"
		}
	}
	switch kind {
	case "exists", "attached", "visible", "hidden", "enabled", "disabled", "checked":
		if loc.Strategy() == "" {
			return fmt.Errorf("assert %q requires a selector", kind)
		}
		st := kind
		if st == "exists" {
			st = "attached"
		}
		ok, err := sess.CheckLocatorState(ctx, loc, frame, st)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("assert failed: %s=%q is not %s", loc.Strategy(), selectorDisplay(loc), kind)
		}
		return nil
	case "text_contains":
		var targetLoc *automation.Locator
		if loc.Strategy() != "" {
			targetLoc = &loc
		}
		actual, err := sess.ExtractScalar(ctx, targetLoc, frame, "text", "")
		if err != nil {
			return err
		}
		if !strings.Contains(actual, expected) {
			return fmt.Errorf("assert text_contains failed: expected %q not found", expected)
		}
		return nil
	case "url_contains":
		actual, err := sess.ExtractScalar(ctx, nil, "", "url", "")
		if err != nil {
			return err
		}
		if !strings.Contains(actual, expected) {
			return fmt.Errorf("assert url_contains failed: url %q does not contain %q", actual, expected)
		}
		return nil
	default:
		return fmt.Errorf("unsupported assert state %q", assertType)
	}
}

func selectorDisplay(loc automation.Locator) string {
	switch {
	case loc.CSS != "":
		return loc.CSS
	case loc.XPath != "":
		return loc.XPath
	case loc.Text != "":
		return loc.Text
	default:
		return ""
	}
}
