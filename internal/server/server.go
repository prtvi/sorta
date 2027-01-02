package server

import (
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/prtvi/sorta/internal/favorites"
	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/meta"
	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/scanner"
	"github.com/prtvi/sorta/internal/video"
)

// Server holds HTTP handlers and an in-process undo stack.
type Server struct {
	video    *video.Manager
	Store    *filesystem.Store
	warmJobs sync.WaitGroup

	moveMu sync.Mutex // serializes file moves and undo across tabs
	undo   map[models.MediaKind][]models.UndoEntry

	libMu    sync.Mutex
	libCache map[models.Bucket]libCacheEntry

	warmMu        sync.Mutex
	warmPersistMu sync.Mutex // serializes meta.json warmDone writes
	warm          thumbWarmState
	warmDone      map[string]meta.WarmDoneEntry
}

type libCacheEntry struct {
	fp        string
	photos    []models.Photo
	bursts    []models.BurstGroup
	singles   []models.Photo
	annotated bool
}

// New creates a Server bound to the given store.
func New(store *filesystem.Store) *Server {
	s := &Server{
		Store:    store,
		undo:     make(map[models.MediaKind][]models.UndoEntry),
		libCache: make(map[models.Bucket]libCacheEntry),
		warmDone: make(map[string]meta.WarmDoneEntry),
	}
	if store != nil {
		s.video = video.New(store.Root, nil, video.DefaultBudget)
	}
	s.loadWarmDoneFromDisk()
	return s
}

// Handler owns one active directory for the lifetime of the HTTP listener.
func (s *Server) Handler() http.Handler {
	handler, _ := s.HandlerWithShutdown()
	return handler
}

// HandlerWithShutdown returns a cleanup function for the current folder,
// including any folder selected after the listener started.
func (s *Server) HandlerWithShutdown() (http.Handler, func()) {
	d := newDirectories(s)
	return withLogging(d.handler()), d.close
}

func (s *Server) photoRoutes() http.Handler {
	mux := http.NewServeMux()
	s.videoRoutes(mux)
	mux.HandleFunc("GET /api/photos", mediaRoute(s.handleListPhotos))
	mux.HandleFunc("GET /api/stats", mediaRoute(s.handleStats))
	mux.HandleFunc("GET /api/posting-status", mediaRoute(s.handlePostingStatus))
	mux.HandleFunc("GET /api/session", mediaRoute(s.handleGetSession))
	mux.HandleFunc("PUT /api/session", mediaRoute(s.handlePutSession))
	mux.HandleFunc("GET /api/favorites", mediaRoute(s.handleGetFavorites))
	mux.HandleFunc("PUT /api/photos/{filename}/star", mediaRoute(s.serialMove(s.handlePutStar)))
	mux.HandleFunc("GET /api/library/{bucket}", mediaRoute(s.handleLibrary))
	mux.HandleFunc("POST /api/library/{bucket}/detect-bursts", photoOnly(s.handleDetectBursts))
	mux.HandleFunc("GET /api/preview/status", photoOnly(s.handlePreviewStatus))
	mux.HandleFunc("POST /api/preview/warmup", photoOnly(s.handlePreviewWarmup))
	mux.HandleFunc("GET /api/photos/{filename}/exif", photoOnly(s.handleExif))
	mux.HandleFunc("POST /api/photos/{filename}/reveal", mediaRoute(s.handleReveal))
	mux.HandleFunc("POST /api/photos/{filename}/action", mediaRoute(s.serialMove(s.handleAction)))
	mux.HandleFunc("POST /api/photos/{filename}/burst-keep", photoOnly(s.serialMove(s.handleBurstKeep)))
	mux.HandleFunc("POST /api/photos/move", mediaRoute(s.serialMove(s.handleMove)))
	mux.HandleFunc("POST /api/photos/move-bulk", mediaRoute(s.serialMove(s.handleMoveBulk)))
	mux.HandleFunc("POST /api/photos/reset-unclassified", mediaRoute(s.serialMove(s.handleResetUnclassified)))
	mux.HandleFunc("POST /api/undo", mediaRoute(s.serialMove(s.handleUndo)))
	mux.HandleFunc("POST /api/export", photoOnly(s.handleExport))
	mux.HandleFunc("GET /photos/{filename}", photoOnly(s.handleServePhoto))
	mux.HandleFunc("GET /photos/{bucket}/{filename}", photoOnly(s.handleServeBucketPhoto))
	return mux
}

func requestKind(r *http.Request) models.MediaKind {
	if !r.URL.Query().Has("kind") {
		return models.PhotoKind
	}
	return models.MediaKind(r.URL.Query().Get("kind"))
}

func mediaRoute(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		k := requestKind(r)
		if len(r.URL.Query()["kind"]) > 1 || (k != models.PhotoKind && k != models.VideoKind) {
			writeError(w, 400, "INVALID_KIND", "Expected photo or video")
			return
		}
		if name := r.PathValue("filename"); name != "" && !scanner.Matches(name, k) {
			writeError(w, 400, "INVALID_FILENAME", "Filename does not match media kind")
			return
		}
		next(w, r)
	}
}

func photoOnly(next http.HandlerFunc) http.HandlerFunc {
	return mediaRoute(func(w http.ResponseWriter, r *http.Request) {
		if requestKind(r) != models.PhotoKind {
			writeError(w, 400, "INVALID_KIND", "Photos only")
			return
		}
		next(w, r)
	})
}

func (s *Server) serialMove(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.moveMu.Lock()
		defer s.moveMu.Unlock()
		if requestKind(r) == models.VideoKind {
			end := s.video.BeginMove()
			defer end()
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, models.ErrorResponse{
		Success: false,
		Error: models.ErrorBody{
			Code:    code,
			Message: message,
		},
	})
}

func (s *Server) recordMoves(kind models.MediaKind, records ...models.ActionRecord) {
	if len(records) == 0 {
		return
	}

	if kind == models.PhotoKind {
		s.invalidateLibraryCache()
	}
	for _, rec := range records {
		if kind == models.VideoKind {
			s.video.Moved(rec.OriginalPath, rec.Destination)
		}
		s.renameFavorite(filepath.Base(rec.OriginalPath), rec.Filename)
	}
	s.undo[kind] = append(s.undo[kind], models.UndoEntry{Records: append([]models.ActionRecord(nil), records...)})
}

func (s *Server) sessionSnapshot() models.SessionStats {
	// Live per-process session counters removed; field kept for API shape.
	return models.SessionStats{}
}

func (s *Server) invalidateLibraryCache() {
	s.libMu.Lock()
	s.libCache = make(map[models.Bucket]libCacheEntry)
	s.libMu.Unlock()
	// Drop only the directory-wide mark so the next status check re-fingerprints.
	// On-disk JPEG caches stay valid (keyed by basename); we must not wipe
	// warm-done and force a full regenerate after every cull move.
	s.invalidateDirectoryWarmMark()
}

func libraryFingerprint(photos []models.Photo) string {
	names := make([]string, len(photos))
	for i, p := range photos {
		names[i] = p.Name
	}
	sort.Strings(names)
	return strings.Join(names, "\n")
}

func (s *Server) renameFavorite(old, next string) {
	if err := favorites.Rename(s.Store.Root, old, next); err != nil {
		log.Printf("could not update favorite after rename: %v", err)
	}
}
