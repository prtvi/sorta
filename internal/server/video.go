package server

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/scanner"
	"github.com/prtvi/sorta/internal/video"
)

func (s *Server) videoRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/video/capabilities", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, s.video.Capabilities(r.Context()))
	})
	mux.HandleFunc("GET /api/video/cache", s.handleVideoCache)
	mux.HandleFunc("DELETE /api/video/cache", s.handleVideoCache)
	mux.HandleFunc("GET /api/video/status", s.videoStatus)
	mux.HandleFunc("GET /api/video/warmup", s.videoWarmup)
	mux.HandleFunc("GET /api/video/{bucket}/{filename}/metadata", s.videoAsset)
	mux.HandleFunc("GET /api/video/{bucket}/{filename}/thumbnail", s.videoAsset)
	mux.HandleFunc("PUT /api/video/{bucket}/{filename}/thumbnail", s.videoAsset)
	mux.HandleFunc("GET /api/video/{bucket}/{filename}/stream", s.videoAsset)
	mux.HandleFunc("POST /api/video/{bucket}/{filename}/proxy", s.videoAsset)
}

// Use the same folder scope as photo startup. The client submits small
// batches so it can stop early and capture browser-only frames as needed.
func (s *Server) videoWarmup(w http.ResponseWriter, r *http.Request) {
	type item struct {
		Name     string `json:"name"`
		Revision string `json:"revision"`
	}
	cached := s.video.PosterRevisions()
	missing := make(map[models.Bucket][]item)
	ready, failed := 0, 0
	for _, bucket := range warmupBuckets() {
		names, err := s.listBucketNames(bucket, models.VideoKind)
		if err != nil {
			writeError(w, 500, "SCAN_FAILED", "Could not scan video folders")
			return
		}
		for _, name := range names {
			if r.Context().Err() != nil {
				return
			}
			src, err := s.videoSource(bucket, name)
			if err != nil {
				failed++
				continue
			}
			if cached[src.Revision] {
				ready++
				continue
			}
			missing[bucket] = append(missing[bucket], item{name, src.Revision})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, struct {
		Ready   int                      `json:"ready"`
		Failed  int                      `json:"failed"`
		Missing map[models.Bucket][]item `json:"missing"`
	}{ready, failed, missing})
}

func (s *Server) handleVideoCache(w http.ResponseWriter, r *http.Request) {
	usage, err := s.video.Cache(r.Method == http.MethodDelete)
	if err != nil {
		writeError(w, 500, "CACHE_ERROR", "Video cache unavailable")
		return
	}
	writeJSON(w, 200, usage)
}

func (s *Server) videoSource(bucket models.Bucket, name string) (video.Source, error) {
	if !scanner.Matches(name, models.VideoKind) {
		return video.Source{}, os.ErrInvalid
	}
	path, err := s.Store.ResolveInBucket(bucket, name)
	if err != nil {
		return video.Source{}, os.ErrInvalid
	}
	if bucket != models.BucketRoot {
		fi, err := os.Lstat(filepath.Dir(path))
		if err != nil || !fi.IsDir() {
			return video.Source{}, os.ErrInvalid
		}
	}
	return video.Inspect(path)
}

func priority(r *http.Request) int {
	switch r.URL.Query().Get("priority") {
	case "current":
		return video.Current
	case "next":
		return video.Next
	case "background":
		return video.Background
	default:
		return video.Visible
	}
}

// Status polling never creates a proxy. Batch poster prefetch is limited to
// one bucket per call so filenames are unambiguous.
func (s *Server) videoStatus(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	bucket := models.Bucket(q.Get("bucket"))
	a := video.Asset(q.Get("asset"))
	names := q["name"]
	if !bucket.Valid() || len(names) == 0 || len(names) > 64 || (a != video.Poster && a != video.Proxy && a != video.Probe) {
		writeError(w, 400, "INVALID_REQUEST", "Expected 1–64 clips in a single bucket and a valid asset")
		return
	}
	statuses := map[string]video.Status{}
	for _, name := range names {
		src, err := s.videoSource(bucket, name)
		if err != nil {
			statuses[name] = video.Status{State: "failed", Error: "Clip unavailable"}
			continue
		}
		statuses[name] = s.video.Request(src, a, priority(r), a != video.Proxy && q.Get("prepare") == "1", false)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, statuses)
}

func (s *Server) videoAsset(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	src, err := s.videoSource(models.Bucket(r.PathValue("bucket")), r.PathValue("filename"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, 404, "NOT_FOUND", "Clip not found")
		} else {
			writeError(w, 400, "INVALID_SOURCE", "Invalid video source")
		}
		return
	}
	if rev := q.Get("rev"); rev != "" && rev != src.Revision {
		writeError(w, 409, "STALE_SOURCE", "Clip changed. Refresh the listing.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	asset := video.Asset(filepath.Base(r.URL.Path))
	if q.Has("kind") && q.Get("kind") != "video" {
		writeError(w, 400, "INVALID_KIND", "Expected video")
		return
	}
	if r.Method == http.MethodPut {
		duration, err := strconv.ParseInt(q.Get("duration_ms"), 10, 64)
		if q.Get("rev") == "" || r.Header.Get("Content-Type") != "image/jpeg" || err != nil || duration <= 0 {
			writeError(w, 400, "INVALID_POSTER", "Expected a revision, duration and JPEG thumbnail")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
		if err != nil {
			writeError(w, 413, "INVALID_POSTER", "Thumbnail too large")
			return
		}
		width, _ := strconv.Atoi(q.Get("width"))
		height, _ := strconv.Atoi(q.Get("height"))
		err = s.video.StorePoster(src, data, duration, width, height)
		switch {
		case errors.Is(err, video.ErrInvalidPoster):
			writeError(w, 400, "INVALID_POSTER", "Invalid thumbnail")
		case errors.Is(err, os.ErrNotExist):
			writeError(w, 409, "STALE_SOURCE", "Clip changed")
		case err != nil:
			writeError(w, 500, "CACHE_ERROR", "Could not cache thumbnail")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	variant := q.Get("variant")
	if asset == "stream" {
		switch variant {
		case "", "original":
			s.serveVideo(w, r, src, "")
			return
		case "proxy":
			s.serveVideo(w, r, src, video.Proxy)
			return
		default:
			writeError(w, 400, "INVALID_VARIANT", "Unknown stream variant")
			return
		}
	}
	p := priority(r)
	if asset == video.Proxy {
		p = video.Current
	}
	st := s.video.Request(src, asset, p, true, q.Get("retry") == "1")
	if st.State == "ready" && asset == video.Poster {
		s.serveVideo(w, r, src, asset)
		return
	}
	code := 200
	if st.State == "pending" || st.State == "busy" {
		code = 202
		w.Header().Set("Retry-After", "1")
	}
	writeJSON(w, code, st)
}

func (s *Server) serveVideo(w http.ResponseWriter, r *http.Request, src video.Source, a video.Asset) {
	var f *os.File
	var err error
	var release func()
	typ := mime.TypeByExtension(strings.ToLower(filepath.Ext(src.Path)))
	if a == "" {
		f, err = os.Open(src.Path)
		if err == nil {
			release = func() { f.Close() }
		}
	} else {
		f, release, err = s.video.Open(src, a)
		typ = "video/mp4"
		if a == video.Poster {
			typ = "image/jpeg"
		}
	}
	if err != nil {
		writeError(w, 404, "NOT_READY", "Video asset unavailable")
		return
	}
	defer release()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeError(w, 404, "NOT_FOUND", "Video unavailable")
		return
	}
	if a == "" && !src.Matches(fi) {
		writeError(w, 409, "STALE_SOURCE", "Clip changed")
		return
	}
	if typ == "" {
		typ = "application/octet-stream"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+src.Revision+"-"+string(a)+`"`)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

// A refresh may use cached capture times. Never reorder a queue in flight.
func (s *Server) enrichVideos(bucket models.Bucket, clips []models.Photo) {
	times := make(map[string]time.Time, len(clips))
	for i := range clips {
		clip := &clips[i]
		src, err := s.videoSource(bucket, clip.Name)
		if err != nil {
			continue
		}
		clip.Revision = src.Revision
		clip.ModifiedAt = src.Modified.Format(time.RFC3339)
		clip.URL = "/api/video/" + string(bucket) + "/" + url.PathEscape(clip.Name) + "/stream?rev=" + src.Revision
		times[clip.Name] = src.Modified
		if md := s.video.Cached(src); md != nil {
			clip.Camera, clip.TakenAt, clip.Video = md.Camera, md.TakenAt, &md.Video
			if t, err := time.Parse("2006-01-02 15:04:05", md.TakenAt); err == nil {
				times[clip.Name] = t
			}
		}
	}
	sort.SliceStable(clips, func(i, j int) bool {
		a, b := clips[i].Name, clips[j].Name
		if times[a].Equal(times[b]) {
			return a < b
		}
		return times[a].Before(times[b])
	})
}
