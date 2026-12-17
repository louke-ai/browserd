package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Cookie represents a browser cookie returned or set via CDP Network.* commands.
type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	URL      string  `json:"url,omitempty"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

// GetCookies fetches cookies (including HttpOnly cookies) via Network.getCookies.
func (c *Client) GetCookies(ctx context.Context, urls []string) ([]Cookie, error) {
	params := map[string]any{}
	if len(urls) > 0 {
		params["urls"] = urls
	}
	var res struct {
		Cookies []Cookie `json:"cookies"`
	}
	if err := c.Call(ctx, "Network.getCookies", params, &res); err != nil {
		return nil, fmt.Errorf("get cookies: %w", err)
	}
	return res.Cookies, nil
}

// SetCookie creates or updates a cookie via Network.setCookie.
func (c *Client) SetCookie(ctx context.Context, cookie Cookie) error {
	if strings.TrimSpace(cookie.Name) == "" {
		return fmt.Errorf("cookie name is required")
	}
	params := map[string]any{
		"name":     cookie.Name,
		"value":    cookie.Value,
		"secure":   cookie.Secure,
		"httpOnly": cookie.HTTPOnly,
	}
	if cookie.URL != "" {
		params["url"] = cookie.URL
	}
	if cookie.Domain != "" {
		params["domain"] = cookie.Domain
	}
	if cookie.Path != "" {
		params["path"] = cookie.Path
	}
	if cookie.SameSite != "" {
		params["sameSite"] = cookie.SameSite
	}
	if cookie.Expires > 0 {
		params["expires"] = cookie.Expires
	}
	var res struct {
		Success bool `json:"success"`
	}
	if err := c.Call(ctx, "Network.setCookie", params, &res); err != nil {
		return fmt.Errorf("set cookie %q: %w", cookie.Name, err)
	}
	if !res.Success {
		return fmt.Errorf("browser rejected cookie %q", cookie.Name)
	}
	return nil
}

// DeleteCookies deletes matching cookies via Network.deleteCookies.
func (c *Client) DeleteCookies(ctx context.Context, name, rawURL, domain, path string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("cookie name is required")
	}
	params := map[string]any{"name": name}
	if rawURL != "" {
		params["url"] = rawURL
	}
	if domain != "" {
		params["domain"] = domain
	}
	if path != "" {
		params["path"] = path
	}
	return c.Call(ctx, "Network.deleteCookies", params, nil)
}

func storageObjectJS(area string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(area)) {
	case "", "local", "localstorage":
		return "window.localStorage", nil
	case "session", "sessionstorage":
		return "window.sessionStorage", nil
	default:
		return "", fmt.Errorf("unsupported storage area %q (expected 'local' or 'session')", area)
	}
}

// GetStorageItem reads a key from localStorage or sessionStorage.
func (c *Client) GetStorageItem(ctx context.Context, contextID int64, area, key string) (string, bool, error) {
	obj, err := storageObjectJS(area)
	if err != nil {
		return "", false, err
	}
	expr := fmt.Sprintf(`(() => {
		const v = %s.getItem(%s);
		if (v === null) return { exists: false, value: "" };
		return { exists: true, value: String(v) };
	})()`, obj, jsQuote(key))
	raw, err := c.EvalInContext(ctx, contextID, expr)
	if err != nil {
		return "", false, err
	}
	var res struct {
		Exists bool   `json:"exists"`
		Value  string `json:"value"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, fmt.Errorf("decode storage item: %w", err)
	}
	return res.Value, res.Exists, nil
}

// SetStorageItem writes a key/value to localStorage or sessionStorage.
// If remove is true, the key is deleted instead.
func (c *Client) SetStorageItem(ctx context.Context, contextID int64, area, key, value string, remove bool) error {
	obj, err := storageObjectJS(area)
	if err != nil {
		return err
	}
	var expr string
	if remove {
		expr = fmt.Sprintf(`(() => { %s.removeItem(%s); return true; })()`, obj, jsQuote(key))
	} else {
		expr = fmt.Sprintf(`(() => { %s.setItem(%s, %s); return true; })()`, obj, jsQuote(key), jsQuote(value))
	}
	_, err = c.EvalBoolInContext(ctx, contextID, expr)
	return err
}
