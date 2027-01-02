package server

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/models"
)

// Each Server stays bound to its original store, including its background jobs.
// Requests hold a read lock through completion so a switch drains active moves,
// exports and session writes before retiring the old Server.
type directories struct {
	mu     sync.RWMutex
	active *Server
	routes http.Handler
	config models.ConfigResponse
	choose func(string) (string, error)
}

func newDirectories(s *Server) *directories {
	d := &directories{choose: filesystem.ChooseDirectory}
	d.activate(s)
	return d
}

func (d *directories) activate(s *Server) {
	d.active = s
	d.routes = s.photoRoutes()
	d.config = models.ConfigResponse{DirectoryID: rand.Text(), Configured: s.Store != nil}
	if s.Store != nil {
		d.config.Root = s.Store.Root
	}
}

func (d *directories) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		d.mu.RLock()
		defer d.mu.RUnlock()
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, d.config)
	})
	mux.HandleFunc("PUT /api/config", d.change)
	mux.HandleFunc("POST /api/config/choose", d.change)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		d.mu.RLock()
		locked := true
		defer func() {
			if locked {
				d.mu.RUnlock()
			}
		}()
		id := r.Header.Get("X-Sorta-Directory")
		if id == "" {
			id = r.URL.Query().Get("dir")
		}
		if id != "" && id != d.config.DirectoryID {
			staleDirectory(w)
			return
		}
		if !d.config.Configured {
			writeError(w, http.StatusServiceUnavailable, "ROOT_NOT_SET", "Photo directory not configured")
			return
		}
		routes := d.routes
		// Long range responses stay bound to the original server and file
		// descriptor, without preventing a folder change.
		if (r.Method == "GET" || r.Method == "HEAD") && strings.HasPrefix(r.URL.Path, "/api/video/") && strings.HasSuffix(r.URL.Path, "/stream") {
			d.mu.RUnlock()
			locked = false
		}
		routes.ServeHTTP(w, r)
	})
	return mux
}

func staleDirectory(w http.ResponseWriter) {
	w.Header().Set("X-Sorta-Stale", "1")
	writeError(w, http.StatusConflict, "DIRECTORY_CHANGED", "The active folder changed. Reload Sorta.")
}

func (d *directories) change(w http.ResponseWriter, r *http.Request) {
	// Never hold the lock while waiting for the native dialog.
	d.mu.RLock()
	before := d.config
	d.mu.RUnlock()
	id := r.Header.Get("X-Sorta-Directory")
	if id != "" && id != before.DirectoryID {
		staleDirectory(w)
		return
	}
	if before.Configured && id == "" {
		writeError(w, http.StatusConflict, "ALREADY_CONFIGURED", "Switching folders requires the current directory ID")
		return
	}
	var req models.ConfigRequest
	if r.Method == http.MethodPost {
		path, err := d.choose("Choose a photo folder for Sorta")
		if errors.Is(err, filesystem.ErrDirectoryCancelled) {
			before.Cancelled = true
			writeJSON(w, http.StatusOK, before)
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "PICKER_FAILED", err.Error())
			return
		}
		req.Path = path
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil || json.Unmarshal(body, &req) != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
			return
		}
	}
	store, err := filesystem.NewStore(req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", err.Error())
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if before.DirectoryID != d.config.DirectoryID {
		staleDirectory(w)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	if store.Root != before.Root {
		if err := store.EnsureClassificationDirs(); err != nil {
			writeError(w, http.StatusInternalServerError, "SETUP_FAILED", "Could not create classification folders")
			return
		}
		d.stopJobs()
		d.activate(New(store))
	}
	writeJSON(w, http.StatusOK, d.config)
}

// stopJobs runs under the directory write lock after requests have drained.
func (d *directories) stopJobs() {
	if d.active.video != nil {
		d.active.video.Close()
	}
	d.active.cancelWarmup()
	d.active.warmJobs.Wait()
}

func (d *directories) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopJobs()
}
