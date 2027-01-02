package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/video"
)

func TestDirectorySwitch(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	for _, root := range []string{a, b} {
		if err := os.WriteFile(filepath.Join(root, "same.jpg"), []byte(root), 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := filesystem.NewStore(a)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureClassificationDirs(); err != nil {
		t.Fatal(err)
	}
	d := newDirectories(New(store))
	h := d.handler()
	id := d.config.DirectoryID
	call := func(method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Sorta-Directory", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	pick := func(path string, err error, status int) models.ConfigResponse {
		t.Helper()
		d.choose = func(string) (string, error) { return path, err }
		result := call("POST", "/api/config/choose", "", status)
		var cfg models.ConfigResponse
		if e := json.Unmarshal([]byte(result), &cfg); e != nil {
			t.Fatal(e)
		}
		return cfg
	}
	call("PUT", "/api/session", `{"mode":"library","lastPhoto":"same.jpg","lastBucket":"liked"}`, 200)
	call("PUT", "/api/photos/same.jpg/star", `{"starred":true}`, 200)
	call("POST", "/api/photos/same.jpg/action", `{"action":"liked"}`, 200)
	original := d.active
	if cfg := pick("", filesystem.ErrDirectoryCancelled, 200); !cfg.Cancelled || cfg.Root != a {
		t.Fatal(cfg)
	}
	pick(filepath.Join(a, "missing"), nil, 400)
	pick(a, nil, 200)
	if d.active != original || d.config.DirectoryID != id {
		t.Fatal("lost current session")
	}
	cfg := pick(b, nil, 200)
	if cfg.Root != b || cfg.DirectoryID == id || cfg.DirectoryID == "" {
		t.Fatal(cfg)
	}
	call("POST", "/api/photos/same.jpg/action", `{"action":"liked"}`, 409)
	call("PUT", "/api/session", `{}`, 409)
	call("POST", "/api/config/choose", "", 409)
	if _, err := os.Stat(filepath.Join(b, "same.jpg")); err != nil {
		t.Fatal(err)
	}
	oldID := id
	id = ""
	call("GET", "/photos/same.jpg?dir="+oldID, "", 409)
	id = cfg.DirectoryID
	if !strings.Contains(call("POST", "/api/undo", "", 200), "nothing_to_undo") {
		t.Fatal("undo leaked")
	}
	for _, endpoint := range []string{"/api/session", "/api/favorites", "/api/library/liked"} {
		if strings.Contains(call("GET", endpoint, "", 200), "same.jpg") {
			t.Fatal("state leaked", endpoint)
		}
	}
	cfg = pick(a, nil, 200)
	if cfg.DirectoryID == oldID || cfg.Root != a {
		t.Fatal(cfg)
	}
	id = cfg.DirectoryID
	for _, endpoint := range []string{"/api/session", "/api/favorites", "/api/library/liked"} {
		if !strings.Contains(call("GET", endpoint, "", 200), "same.jpg") {
			t.Fatal("missing saved state", endpoint)
		}
	}
	if !strings.Contains(call("POST", "/api/undo", "", 200), "nothing_to_undo") {
		t.Fatal("old undo revived")
	}
}

func TestSwitchDuringPicker(t *testing.T) {
	d := newDirectories(New(nil))
	h := d.handler()
	b := t.TempDir()
	d.choose = func(string) (string, error) {
		body, _ := json.Marshal(models.ConfigRequest{Path: b})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(string(body))))
		if w.Code != 200 {
			t.Fatal(w.Body)
		}
		return t.TempDir(), nil
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/config/choose", nil))
	if w.Code != 409 || d.config.Root != b {
		t.Fatal("outdated dialog replaced active folder")
	}
}

func TestStopVideoJobs(t *testing.T) {
	for _, action := range []string{"switch", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			root := t.TempDir()
			store, err := filesystem.NewStore(root)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "job.mov")
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			source, err := video.Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			s := New(store)
			s.video.Close()
			started, stopped := make(chan struct{}), make(chan struct{})
			s.video = video.New(root, func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
				close(started)
				<-ctx.Done()
				close(stopped)
				return nil, ctx.Err()
			}, video.DefaultBudget)
			h, cleanup := s.HandlerWithShutdown()
			s.video.Request(source, video.Proxy, video.Current, true, false)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				cleanup()
				t.Fatal("job never started")
			}
			if action == "switch" {
				defer cleanup()
				w := httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest("GET", "/api/config", nil))
				var config models.ConfigResponse
				if err := json.Unmarshal(w.Body.Bytes(), &config); err != nil {
					t.Fatal(err)
				}
				body, _ := json.Marshal(models.ConfigRequest{Path: t.TempDir()})
				r := httptest.NewRequest("PUT", "/api/config", strings.NewReader(string(body)))
				r.Header.Set("X-Sorta-Directory", config.DirectoryID)
				w = httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatal(w.Body.String())
				}
			} else {
				cleanup()
			}
			select {
			case <-stopped:
			default:
				t.Fatal("returned before worker stopped")
			}
		})
	}
}
