package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"browserd/internal/session"
)

func TestProfileHTTPValidation(t *testing.T) {
	paths := []string{"/preview", "/execute", "/verify"}
	handler := NewServer(0, nil, nil).Handler()
	for _, path := range paths {
		for _, raw := range []string{`""`, `null`, `123`, `"../work"`, `"-work"`, `"Work"`, `"` + strings.Repeat("a", 65) + `"`} {
			body := `{"task_id":"task","input":{"action":"ax_tree","profile":` + raw + `}}`
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest {
				t.Errorf("%s profile %s: got HTTP %d", path, raw, res.Code)
			}
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"input":{"action":"ax_tree","profile":"work"}}`))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusBadRequest {
			t.Errorf("%s without task_id: got HTTP %d", path, res.Code)
		}
	}

	body := `{"task_id":"task","input":{"action":"ax_tree","profile":"work"}}`
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/preview", strings.NewReader(body)))
	var preview struct {
		Details struct{ Profile string }
	}
	if err := json.Unmarshal(res.Body.Bytes(), &preview); err != nil || res.Code != http.StatusOK || preview.Details.Profile != "work" {
		t.Fatalf("preview omitted the selected profile: HTTP %d %s", res.Code, res.Body)
	}
}

func TestVerifyWithoutSessionDoesNotCreateProfile(t *testing.T) {
	root := t.TempDir()
	named := filepath.Join(root, "named")
	pool := session.NewSessionPool(filepath.Join(root, "default"), true, session.WithNamedProfilesDir(named))
	defer pool.Close()
	handler := NewServer(0, pool, nil).Handler()
	res := httptest.NewRecorder()
	body := `{"task_id":"missing","input":{"profile":"work"}}`
	handler.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/verify", strings.NewReader(body)))
	var verification struct{ Status string }
	if err := json.Unmarshal(res.Body.Bytes(), &verification); err != nil || res.Code != http.StatusOK || verification.Status != "unknown" {
		t.Fatalf("unexpected verification: HTTP %d %s", res.Code, res.Body)
	}
	if _, err := os.Stat(named); !os.IsNotExist(err) {
		t.Fatalf("verify created the profile root or could not check it: %v", err)
	}
}
