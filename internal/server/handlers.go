package server

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/prtvi/sorta/internal/burst"
	"github.com/prtvi/sorta/internal/exifmeta"
	exportpkg "github.com/prtvi/sorta/internal/export"
	"github.com/prtvi/sorta/internal/favorites"
	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/preview"
	"github.com/prtvi/sorta/internal/scanner"
	"github.com/prtvi/sorta/internal/session"
)

func (s *Server) handleListPhotos(w http.ResponseWriter, r *http.Request) {
	// Cull mode: plain scan only — burst detection lives in Library.
	photos, err := s.Store.ListMedia(models.BucketRoot, requestKind(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan media files")
		return
	}
	stats, err := s.Store.MediaStats(requestKind(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STATS_FAILED", "Could not collect stats")
		return
	}
	if requestKind(r) == models.VideoKind {
		s.enrichVideos(models.BucketRoot, photos)
	}
	writeJSON(w, http.StatusOK, models.PhotosResponse{
		Photos: photos,
		Stats:  stats,
	})
}

// Recheck the directory entries on every request. Edits arrive outside Sorta,
// so neither the library cache nor the number of files identifies a match.
func (s *Server) handlePostingStatus(w http.ResponseWriter, r *http.Request) {
	posting, err := s.listBucketNames(models.BucketPosting, requestKind(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not read Posting")
		return
	}
	posted, err := s.listBucketNames(models.BucketPosted, requestKind(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not read Posted")
		return
	}

	stem := func(name string) string {
		return strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	}
	byStem := make(map[string]string, len(posted))
	for _, name := range posted {
		key := stem(name)
		// ListImageNames is sorted. Use one consistent filename for the tooltip.
		if key != "" && byStem[key] == "" {
			byStem[key] = name
		}
	}
	matches := make(map[string]string, len(posting))
	for _, name := range posting {
		matches[name] = byStem[stem(name)] // Empty means pending.
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Matches     map[string]string `json:"matches"`
		PostedCount int               `json:"postedCount"`
	}{matches, len(posted)})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.Store.MediaStats(requestKind(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "STATS_FAILED", "Could not collect stats")
		return
	}
	writeJSON(w, http.StatusOK, models.StatsResponse{
		Filesystem: stats,
		Session:    s.sessionSnapshot(),
	})
}

// Auto-select only at startup, never when a cull queue becomes empty.
func (s *Server) startupKind(preferred models.MediaKind) models.MediaKind {
	var photos, videos bool
	for _, dir := range append([]string{""}, filesystem.ClassificationDirs...) {
		entries, err := os.ReadDir(filepath.Join(s.Store.Root, dir))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			photos = photos || scanner.IsSupportedImage(entry.Name())
			videos = videos || entry.Type().IsRegular() && scanner.Matches(entry.Name(), models.VideoKind)
			if photos && videos {
				return preferred
			}
		}
	}
	if videos {
		return models.VideoKind
	}
	return models.PhotoKind
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	kind := requestKind(r)
	st, last, _ := session.LoadKind(s.Store.Root, kind)
	if r.URL.Query().Get("startup") == "1" {
		last = s.startupKind(last)
		if last != kind {
			st, _, _ = session.LoadKind(s.Store.Root, last)
		}
	}
	writeJSON(w, 200, struct {
		models.SessionState
		LastKind models.MediaKind `json:"lastKind"`
	}{st, last})
}

func (s *Server) handlePutSession(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var st models.SessionState
	if err := json.Unmarshal(body, &st); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if err := session.SaveKind(s.Store.Root, requestKind(r), st, r.URL.Query().Get("activate") == "1"); err != nil {
		writeError(w, http.StatusInternalServerError, "SESSION_SAVE_FAILED", "Could not save session")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleGetFavorites(w http.ResponseWriter, r *http.Request) {
	st, _ := favorites.Load(s.Store.Root)
	names := []string{}
	for _, n := range st.Names {
		if scanner.Matches(n, requestKind(r)) {
			names = append(names, n)
		}
	}
	st.Names = names
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handlePutStar(w http.ResponseWriter, r *http.Request) {
	filename, err := filesystem.SanitizeFilename(r.PathValue("filename"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.StarRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if req.Starred {
		if _, err := s.Store.FindInLibrary(filename); err != nil {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "File not found")
			return
		}
	}
	if _, err := favorites.SetStarred(s.Store.Root, filename, req.Starred); err != nil {
		writeError(w, http.StatusInternalServerError, "FAVORITES_SAVE_FAILED", "Could not save favorites")
		return
	}
	writeJSON(w, http.StatusOK, models.StarResponse{
		Success:  true,
		Filename: filename,
		Starred:  req.Starred,
	})
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	bucket := models.Bucket(r.PathValue("bucket"))
	if !bucket.LibraryBucket() {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid library bucket")
		return
	}

	// Video discovery is cheap and must never consume the annotated photo cache.
	if requestKind(r) == models.VideoKind {
		clips, err := s.Store.ListMedia(bucket, models.VideoKind)
		if err != nil {
			writeError(w, 500, "SCAN_FAILED", "Could not list videos")
			return
		}
		s.enrichVideos(bucket, clips)
		size, _ := s.Store.BucketDirSize(bucket)
		writeJSON(w, 200, models.LibraryResponse{Bucket: bucket, Photos: clips, Singles: clips, Bursts: []models.BurstGroup{}, DirSizeBytes: size})
		return
	}
	// Cheap name-list fingerprint first — avoid EXIF rescan when cache is warm.
	names, err := s.listBucketImageNames(bucket)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan library bucket")
		return
	}
	fp := bucketImageFingerprint(names)

	var photos []models.Photo
	bursts := []models.BurstGroup{}
	singles := []models.Photo{}

	s.libMu.Lock()
	cached, hit := s.libCache[bucket]
	s.libMu.Unlock()
	if hit && cached.fp == fp {
		photos = cached.photos
		if cached.annotated {
			bursts = cached.bursts
			singles = cached.singles
		} else {
			singles = cached.singles
			if singles == nil {
				singles = cached.photos
			}
		}
		if bursts == nil {
			bursts = []models.BurstGroup{}
		}
		if singles == nil {
			singles = []models.Photo{}
		}
		if photos == nil {
			photos = []models.Photo{}
		}
	} else {
		photos, err = s.Store.ListLibraryBucket(bucket)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan library bucket")
			return
		}
		singles = photos
		s.libMu.Lock()
		s.libCache[bucket] = libCacheEntry{fp: fp, photos: photos, bursts: nil, singles: photos, annotated: false}
		s.libMu.Unlock()
	}

	// Skip CollectStats here — it walks the whole tree (BytesInTree). Counts come
	// from /api/stats or move responses; this endpoint only lists + bucket size.
	var dirSize int64
	if n, err := s.Store.BucketDirSize(bucket); err == nil {
		dirSize = n
	}

	writeJSON(w, http.StatusOK, models.LibraryResponse{
		Bucket:       bucket,
		Photos:       photos,
		Bursts:       bursts,
		Singles:      singles,
		DirSizeBytes: dirSize,
	})
}

func (s *Server) handleDetectBursts(w http.ResponseWriter, r *http.Request) {
	bucket := models.Bucket(r.PathValue("bucket"))
	if !bucket.LibraryBucket() {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid library bucket")
		return
	}
	photos, err := s.Store.ListLibraryBucket(bucket)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan library bucket")
		return
	}
	dir, err := s.Store.BucketDir(bucket)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid library bucket")
		return
	}

	fp := libraryFingerprint(photos)
	photos = burst.AnnotateDir(dir, photos, burst.DefaultMaxGap, burst.DefaultMinSize)
	bursts, singles := burst.GroupBursts(photos)

	s.libMu.Lock()
	s.libCache[bucket] = libCacheEntry{
		fp:        fp,
		photos:    photos,
		bursts:    bursts,
		singles:   singles,
		annotated: true,
	}
	s.libMu.Unlock()

	var dirSize int64
	if n, err := s.Store.BucketDirSize(bucket); err == nil {
		dirSize = n
	}

	writeJSON(w, http.StatusOK, models.LibraryResponse{
		Bucket:       bucket,
		Photos:       photos,
		Bursts:       bursts,
		Singles:      singles,
		DirSizeBytes: dirSize,
	})
}

func (s *Server) resolvePhotoPath(filename string, from models.Bucket) (string, error) {
	var path string
	var err error
	if from.LibraryBucket() {
		path, err = s.Store.ResolveInBucket(from, filename)
	} else {
		path, err = s.Store.ResolveInRoot(filename)
		if err == nil {
			if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
				path, err = s.Store.FindInLibrary(filename)
			}
		}
	}
	return path, err
}

func (s *Server) handleExif(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	path, err := s.resolvePhotoPath(filename, models.Bucket(r.URL.Query().Get("from")))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "Photo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "FILE_READ_FAILED", "Could not read photo")
		return
	}

	meta, err := exifmeta.Read(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "EXIF_READ_FAILED", "Could not read EXIF")
		return
	}
	writeJSON(w, http.StatusOK, models.ExifMetadata{
		Camera:      meta.Camera,
		Lens:        meta.Lens,
		FocalLength: meta.FocalLength,
		Aperture:    meta.Aperture,
		Shutter:     meta.Shutter,
		ISO:         meta.ISO,
		TakenAt:     meta.TakenAt,
		HasGPS:      meta.HasGPS,
	})
}

// RevealHook opens a path in the system file manager. Tests may replace it.
var RevealHook = filesystem.RevealInFileManager

func (s *Server) handleReveal(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	path, err := s.resolvePhotoPath(filename, models.Bucket(r.URL.Query().Get("from")))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "File not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "FILE_READ_FAILED", "Could not read file")
		return
	}
	if err := RevealHook(path); err != nil {
		writeError(w, http.StatusInternalServerError, "REVEAL_FAILED", "Could not show file in file manager")
		return
	}
	writeJSON(w, http.StatusOK, models.RevealResponse{Success: true, Path: path})
}

func (s *Server) serveImage(w http.ResponseWriter, r *http.Request, path, filename string) {
	size := preview.ParseSize(r.URL.Query().Get("size"))
	// Each image request regenerates a missing/stale preview — this is how
	// failed warmup converts heal when Library tiles or the viewer load.
	jpegPath, err := preview.DisplayJPEG(s.Store.Root, path, size)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusInternalServerError, "PREVIEW_FAILED", "Could not generate image preview")
		return
	}

	f, err := os.Open(jpegPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "Photo not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "FILE_READ_FAILED", "Could not read photo")
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "FILE_READ_FAILED", "Could not read photo")
		return
	}
	if info.IsDir() {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}

	serveName := strings.TrimSuffix(filename, filepath.Ext(filename)) + ".jpg"
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, serveName, info.ModTime(), f)
}

func (s *Server) handleServePhoto(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	path, err := s.Store.ResolveInRoot(filename)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	s.serveImage(w, r, path, filename)
}

func (s *Server) handleServeBucketPhoto(w http.ResponseWriter, r *http.Request) {
	bucket := models.Bucket(r.PathValue("bucket"))
	filename := r.PathValue("filename")
	if !bucket.LibraryBucket() {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid bucket")
		return
	}
	path, err := s.Store.ResolveInBucket(bucket, filename)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	s.serveImage(w, r, path, filename)
}

// A post-commit scan failure must never invite a second move.
func (s *Server) mutationStats(kind models.MediaKind) *models.Stats {
	stats, err := s.Store.MediaStats(kind)
	if err != nil {
		log.Printf("refresh stats after move: %v", err)
		return nil
	}
	return &stats
}

func (s *Server) matchesRevision(bucket models.Bucket, name, rev string) bool {
	src, err := s.videoSource(bucket, name)
	return err == nil && src.Revision == rev
}

// Old clients may omit rev. New video clients bind decisions (including retries)
// to the revision seen in the viewer, even if the filename is later reused.
func (s *Server) currentClip(w http.ResponseWriter, r *http.Request, bucket models.Bucket, name string) bool {
	rev := r.URL.Query().Get("rev")
	if requestKind(r) != models.VideoKind || rev == "" {
		return true
	}
	if !s.matchesRevision(bucket, name, rev) {
		writeError(w, http.StatusConflict, "CLIP_CHANGED", "Clip changed or disappeared. Refresh the folder before moving it.")
		return false
	}
	return true
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	if _, err := filesystem.SanitizeFilename(filename); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.ActionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if !req.Action.Valid() {
		writeError(w, http.StatusBadRequest, "INVALID_ACTION", "Action must be liked, shortlisted, posting, disliked, or sharing")
		return
	}

	if !s.currentClip(w, r, models.BucketRoot, filename) {
		return
	}
	rec, err := s.Store.MoveToClassification(filename, req.Action)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "File not found")
			return
		}
		if strings.Contains(err.Error(), "invalid") {
			writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
			return
		}
		writeError(w, http.StatusInternalServerError, "FILE_MOVE_FAILED", "Could not move file")
		return
	}

	s.recordMoves(requestKind(r), *rec)

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.ActionResponse{
		Success: true,
		Photo:   filename, Destination: rec.Filename,
		Action: req.Action,
		Stats:  stats,
	})
}

func (s *Server) handleBurstKeep(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	if _, err := filesystem.SanitizeFilename(filename); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.BurstKeepRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if req.KeepAction == "" {
		req.KeepAction = models.ActionLiked
	}
	if req.RestAction == "" {
		req.RestAction = models.ActionDisliked
	}
	if req.From == "" {
		req.From = models.BucketRoot
	}
	if !req.KeepAction.Valid() || !req.RestAction.Valid() || !req.From.Valid() {
		writeError(w, http.StatusBadRequest, "INVALID_ACTION", "Invalid keep_action, rest_action, or from")
		return
	}
	if !req.From.Movable() {
		writeError(w, http.StatusBadRequest, "IMMUTABLE_BUCKET", "Posted is Finder-managed; photos cannot be moved in or out")
		return
	}

	photos, err := s.Store.ListLibraryBucket(req.From)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan photos")
		return
	}
	dir, err := s.Store.BucketDir(req.From)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid from bucket")
		return
	}
	photos = burst.AnnotateDir(dir, photos, burst.DefaultMaxGap, burst.DefaultMinSize)

	var keepPhoto *models.Photo
	for i := range photos {
		if photos[i].Name == filename {
			keepPhoto = &photos[i]
			break
		}
	}
	if keepPhoto == nil {
		writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "Photo not found")
		return
	}
	if keepPhoto.BurstID == "" || keepPhoto.BurstSize < 2 {
		writeError(w, http.StatusBadRequest, "NOT_IN_BURST", "Photo is not part of a burst")
		return
	}

	members := burst.Members(photos, keepPhoto.BurstID)
	moved := make([]string, 0, len(members))
	var records []models.ActionRecord

	for _, name := range members {
		to := req.RestAction.ToBucket()
		if name == filename {
			to = req.KeepAction.ToBucket()
		}
		if req.From == to {
			continue
		}
		rec, err := s.Store.MoveBetweenBuckets(name, req.From, to)
		if err != nil {
			if len(records) > 0 {
				s.recordMoves(requestKind(r), records...)
			}
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "Photo not found during burst keep")
				return
			}
			writeError(w, http.StatusInternalServerError, "FILE_MOVE_FAILED", "Could not complete burst keep")
			return
		}
		records = append(records, *rec)
		moved = append(moved, name)
	}

	s.recordMoves(requestKind(r), records...)

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.BurstKeepResponse{
		Success: true,
		Kept:    filename,
		Moved:   moved,
		Stats:   stats,
	})
}

func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.MoveRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if _, err := filesystem.SanitizeFilename(req.Filename); err != nil || !scanner.Matches(req.Filename, requestKind(r)) {
		writeError(w, http.StatusBadRequest, "INVALID_FILENAME", "Invalid filename")
		return
	}
	if !req.From.Valid() || !req.To.Valid() {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid from/to bucket")
		return
	}
	if !req.From.Movable() || !req.To.Movable() {
		writeError(w, http.StatusBadRequest, "IMMUTABLE_BUCKET", "Posted is Finder-managed. Files cannot be moved in or out.")
		return
	}

	if !s.currentClip(w, r, req.From, req.Filename) {
		return
	}
	rec, err := s.Store.MoveBetweenBuckets(req.Filename, req.From, req.To)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "PHOTO_NOT_FOUND", "File not found")
			return
		}
		if strings.Contains(err.Error(), "same") {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "FILE_MOVE_FAILED", "Could not move file")
		return
	}

	s.recordMoves(requestKind(r), *rec)

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.MoveResponse{
		Success:  true,
		Filename: req.Filename, Destination: rec.Filename,
		From:  req.From,
		To:    req.To,
		Stats: stats,
	})
}

func (s *Server) handleMoveBulk(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.BulkMoveRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if !req.To.Valid() {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Invalid destination bucket")
		return
	}
	if !req.To.Movable() {
		writeError(w, http.StatusBadRequest, "IMMUTABLE_BUCKET", "Posted is Finder-managed. Files cannot be moved in or out.")
		return
	}
	if len(req.Photos) == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "No files provided")
		return
	}

	kind := requestKind(r)
	for _, item := range req.Photos {
		if _, err := filesystem.SanitizeFilename(item.Filename); err != nil || !scanner.Matches(item.Filename, kind) || !item.From.Movable() || item.From == req.To {
			writeError(w, 400, "INVALID_REQUEST", "Invalid bulk move source or media kind")
			return
		}
	}
	// Reject a stale selection before moving even its first item.
	if kind == models.VideoKind {
		for _, item := range req.Photos {
			if item.Revision == "" {
				writeError(w, 400, "MISSING_REVISION", "Refresh the video selection before moving it.")
				return
			}
			if !s.matchesRevision(item.From, item.Filename, item.Revision) {
				writeError(w, 409, "CLIP_CHANGED", "A selected clip changed or disappeared. Refresh your selection.")
				return
			}
		}
	}
	results := make([]models.BulkMoveItemResult, 0, len(req.Photos))
	var records []models.ActionRecord
	moved, failed := 0, 0
	for _, item := range req.Photos {
		res := models.BulkMoveItemResult{Filename: item.Filename}
		// An external edit may occur during a long batch.
		if kind == models.VideoKind {
			if !s.matchesRevision(item.From, item.Filename, item.Revision) {
				res.Error = "CLIP_CHANGED"
				failed++
				results = append(results, res)
				continue
			}
		}
		rec, err := s.Store.MoveBetweenBuckets(item.Filename, item.From, req.To)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				res.Error = "PHOTO_NOT_FOUND"
			} else {
				res.Error = "FILE_MOVE_FAILED"
			}
			failed++
			results = append(results, res)
			continue
		}
		res.Success = true
		res.Destination = rec.Filename
		moved++
		records = append(records, *rec)
		results = append(results, res)
	}

	s.recordMoves(requestKind(r), records...)

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.BulkMoveResponse{
		Success:     failed == 0,
		MovedCount:  moved,
		FailedCount: failed,
		Results:     results,
		Stats:       stats,
	})
}

func (s *Server) handleResetUnclassified(w http.ResponseWriter, r *http.Request) {
	sources := []models.Bucket{
		models.BucketLiked,
		models.BucketShortlisted,
		models.BucketPosting,
		models.BucketSharing,
		models.BucketDisliked,
	}
	var records []models.ActionRecord
	moved, failed := 0, 0

	// Finish discovery before moving anything so a scan error cannot strand
	// an unrecorded partial reset.
	names := make(map[models.Bucket][]string)
	for _, from := range sources {
		files, err := s.listBucketNames(from, requestKind(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SCAN_FAILED", "Could not scan library bucket")
			return
		}
		names[from] = files
	}
	for _, from := range sources {
		for _, name := range names[from] {
			rec, err := s.Store.MoveBetweenBuckets(name, from, models.BucketRoot)
			if err != nil {
				failed++
				continue
			}
			records = append(records, *rec)
			moved++
		}
	}

	s.recordMoves(requestKind(r), records...)

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.ResetUnclassifiedResponse{
		Success:     failed == 0,
		MovedCount:  moved,
		FailedCount: failed,
		Stats:       stats,
	})
}

func (s *Server) handleUndo(w http.ResponseWriter, r *http.Request) {
	kind := requestKind(r)
	if len(s.undo[kind]) == 0 {
		writeJSON(w, http.StatusOK, models.UndoResponse{
			Success: false,
			Reason:  "nothing_to_undo",
		})
		return
	}
	entry := s.undo[kind][len(s.undo[kind])-1]
	s.undo[kind] = s.undo[kind][:len(s.undo[kind])-1]

	restored := make([]models.UndoPhoto, 0, len(entry.Records))
	var lastName string
	var retry []models.ActionRecord
	var failures []models.UndoFailure
	for i := len(entry.Records) - 1; i >= 0; i-- {
		rec := entry.Records[i]
		name, err := s.Store.UndoMove(rec)
		if err != nil {
			code := "FILE_MOVE_FAILED"
			if errors.Is(err, filesystem.ErrUndoChanged) {
				code = "FILE_CHANGED"
			} else if errors.Is(err, os.ErrNotExist) {
				code = "FILE_MISSING"
			}
			failures = append(failures, models.UndoFailure{Filename: rec.Filename, Bucket: rec.ToBucket, Code: code})
			retry = append(retry, rec)
			continue
		}
		if kind == models.VideoKind {
			s.video.Moved(rec.Destination, filepath.Join(filepath.Dir(rec.OriginalPath), name))
		}
		s.renameFavorite(rec.Filename, name)
		lastName = name
		bucket := rec.FromBucket
		if bucket == "" {
			bucket = models.BucketRoot
		}
		url := "/photos/" + name
		if bucket.LibraryBucket() {
			url = "/photos/" + string(bucket) + "/" + name
		}
		if kind == models.VideoKind {
			url = ""
		}
		restored = append(restored, models.UndoPhoto{
			Name:   name,
			URL:    url,
			Bucket: bucket,
		})
	}

	if len(retry) > 0 {
		// Undo walks backwards. Preserve the original order for the next attempt.
		slices.Reverse(retry)
		s.undo[kind] = append(s.undo[kind], models.UndoEntry{Records: retry})
	}
	if kind == models.PhotoKind {
		s.invalidateLibraryCache()
	}

	stats := s.mutationStats(requestKind(r))

	writeJSON(w, http.StatusOK, models.UndoResponse{
		Success:  len(failures) == 0,
		Failures: failures,
		Photo:    lastName,
		Photos:   restored,
		Count:    len(restored),
		Stats:    stats,
	})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Could not read request body")
		return
	}
	var req models.ExportRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Destination) == "" {
		writeError(w, http.StatusBadRequest, "INVALID_DESTINATION", "Destination path is required")
		return
	}
	if !exportpkg.Exportable(req.Bucket) {
		writeError(w, http.StatusBadRequest, "INVALID_BUCKET", "Export is only available for liked, shortlisted, posting, and sharing")
		return
	}

	res, err := exportpkg.Bucket(s.Store, exportpkg.Options{
		Bucket:      req.Bucket,
		Destination: req.Destination,
		BatchSize:   req.BatchSize,
		MaxBytes:    req.MaxBytes,
		Mode:        req.Mode,
		Names:       req.Names,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "EXPORT_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, models.ExportResponse{
		Success:     res.Failed == 0,
		Destination: res.Destination,
		BatchSize:   res.BatchSize,
		MaxBytes:    res.MaxBytes,
		Mode:        res.Mode,
		Exported:    res.Exported,
		Failed:      res.Failed,
		Batches:     res.Batches,
		BatchDirs:   res.BatchDirs,
		Errors:      res.Errors,
	})
}
