package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"browserd/internal/session"
)

func TestServerStatusAndLifecycleEndpoints(t *testing.T) {
	root := t.TempDir()
	pool := session.NewSessionPool(filepath.Join(root, "default"), true, session.WithNamedProfilesDir(root))
	defer pool.Close()

	srv := NewServer(0, pool, nil)
	handler := srv.Handler()

	// 1. GET /status returns valid PoolStatus JSON.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status returned %d: %s", rec.Code, rec.Body.String())
	}
	var st session.PoolStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode /status: %v", err)
	}
	if st.ActiveTasks != 0 || st.ProfileCnt != 0 {
		t.Fatalf("expected empty pool status, got %+v", st)
	}

	// 2. POST /execute with close(target=session) succeeds cleanly even when no session exists.
	body := []byte(`{"task_id":"task-clean","step_id":"s1","input":{"action":"close","target":"session"}}`)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/execute", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("close(session) returned %d: %s", rec.Code, rec.Body.String())
	}

	// 3. POST /execute with close(target=profile) succeeds cleanly even when profile is stopped.
	body = []byte(`{"task_id":"task-clean","step_id":"s2","input":{"action":"close","target":"profile","profile":"default"}}`)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/execute", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("close(profile) returned %d: %s", rec.Code, rec.Body.String())
	}

	// 4. POST /cancel handles task_id cleanly.
	body = []byte(`{"task_id":"task-clean","step_id":"s3"}`)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/cancel", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /cancel returned %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Default capacity in /describe is 1 (unless LOUKE_BROWSER_CAPACITY overrides).
	t.Setenv("LOUKE_BROWSER_CAPACITY", "")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/describe", nil)
	handler.ServeHTTP(rec, req)
	var desc struct {
		Needs []struct {
			Capacity int `json:"capacity"`
		} `json:"needs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &desc); err != nil || len(desc.Needs) == 0 {
		t.Fatalf("decode /describe: %v", err)
	}
	if desc.Needs[0].Capacity != 1 {
		t.Fatalf("expected default browser capacity 1, got %d", desc.Needs[0].Capacity)
	}
}
