package server_test

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/server"
	"github.com/prtvi/sorta/internal/video"
)

func TestVideoStream(t *testing.T) {
	s := mixedShoot(t, "clip.MOV", "liked/test.mp4")
	var clips models.PhotosResponse
	s.call("GET", "photos?kind=video", "", 200, &clips)
	clip := clips.Photos[0]
	if clip.Revision == "" || !strings.Contains(clip.URL, clip.Revision) {
		t.Fatal(clip)
	}
	for _, tc := range []struct {
		method, rng string
		code        int
		body        string
	}{
		{"GET", "", 200, "clip.MOV"}, {"HEAD", "", 200, ""}, {"GET", "bytes=1-3", 206, "lip"}, {"GET", "bytes=-3", 206, "MOV"}, {"GET", "bytes=25-", 416, ""},
	} {
		req := httptest.NewRequest(tc.method, clip.URL, nil)
		req.Header.Set("Range", tc.rng)
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, req)
		if w.Code != tc.code || tc.code != 416 && w.Body.String() != tc.body {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		if tc.code == 206 && w.Header().Get("Content-Range") == "" {
			t.Fatal("missing Content-Range")
		}
	}
	s.call("GET", "video/liked/test.mp4/stream", "", 200, nil)
	s.call("GET", "video/root/clip.MOV/stream?variant=proxy", "", 404, nil)
	s.call("GET", "video/root/clip.MOV/stream?variant=unknown", "", 400, nil)
	s.call("GET", "video/root/clip.MOV/stream?rev=old", "", 409, nil)
	if err := os.WriteFile(filepath.Join(s.root, clip.Name), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	s.call("GET", strings.TrimPrefix(clip.URL, "/api/"), "", 409, nil)
}

func TestVideoIsolation(t *testing.T) {
	s := mixedShoot(t, "test.mp4")
	if err := os.Symlink(filepath.Join(s.root, "A.jpg"), filepath.Join(s.root, "escape.mov")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"root/A.jpg", "root/escape.mov", "root/%2e%2e%2ftest.mp4", "unknown/test.mp4", ".sorta/test.mp4"} {
		s.call("GET", "video/"+path+"/stream", "", 400, nil)
	}
	var states map[string]struct{ State string }
	s.call("GET", "video/status?bucket=root&name=test.mp4&asset=proxy&prepare=1", "", 200, &states)
	if states["test.mp4"].State != "idle" {
		t.Fatal(states)
	}
	s.call("GET", "video/root/test.mp4/stream?dir=stale", "", 409, nil)
	s.call("POST", "photos/test.mp4/action?kind=video", `{"action":"liked"}`, 200, nil)
	s.call("GET", "video/root/test.mp4/stream", "", 404, nil)
	s.call("GET", "video/liked/test.mp4/stream", "", 200, nil)
	s.call("POST", "undo?kind=video", "", 200, nil)
	s.call("GET", "video/root/test.mp4/stream", "", 200, nil)
}

// Simulate a client dropping the connection without requiring a local listener.
type disconnected struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *disconnected) Write([]byte) (int, error) { w.writes++; return 0, io.ErrClosedPipe }

func TestStreamDisconnect(t *testing.T) {
	s := mixedShoot(t, "big.mp4")
	if err := os.Truncate(filepath.Join(s.root, "big.mp4"), 8<<20); err != nil {
		t.Fatal(err)
	}
	w := &disconnected{ResponseRecorder: httptest.NewRecorder()}
	s.h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/video/root/big.mp4/stream", nil))
	if w.writes != 1 {
		t.Fatalf("writes after disconnect: %d", w.writes)
	}
	s.call(http.MethodGet, "photos", "", 200, nil)
}

func TestBrowserPosterCache(t *testing.T) {
	s := mixedShoot(t, "shot.mp4")
	var listing models.PhotosResponse
	s.call("GET", "photos?kind=video", "", 200, &listing)
	rev := listing.Photos[0].Revision
	endpoint := "/api/video/root/shot.mp4/thumbnail?rev=" + rev + "&duration_ms=2500&width=1920&height=1080"
	put := func(data []byte, code int) {
		t.Helper()
		req := httptest.NewRequest("PUT", endpoint, bytes.NewReader(data))
		req.Header.Set("Content-Type", "image/jpeg")
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
		}
	}
	frame := func(width int) []byte {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, width, 90)), nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	jpg := frame(160)
	put([]byte("invalid"), 400)
	put(frame(481), 400)
	put(make([]byte, 513<<10), 413)
	put(jpg, 204)
	put(frame(120), 204) // a duplicate request cannot overwrite the cached frame

	// Reopen the same shoot with an empty in-memory job table.
	store, err := filesystem.NewStore(s.root)
	if err != nil {
		t.Fatal(err)
	}
	handler, closeServer := server.New(store).HandlerWithShutdown()
	defer closeServer()
	s.h = handler
	check := func(bucket string) {
		t.Helper()
		var plan struct {
			Ready   int
			Missing map[string][]models.Photo
		}
		s.call("GET", "video/warmup", "", 200, &plan)
		if plan.Ready != 1 || len(plan.Missing) != 0 {
			t.Fatalf("warmup requested cached poster: %+v", plan)
		}
		var statuses map[string]video.Status
		s.call("GET", "video/status?bucket="+bucket+"&asset=thumbnail&name=shot.mp4", "", 200, &statuses)
		st := statuses["shot.mp4"]
		if st.State != "ready" || st.Metadata == nil || st.Metadata.Video.Width != 1920 || st.Metadata.Video.DurationMS == nil || *st.Metadata.Video.DurationMS != 2500 {
			t.Fatal(st)
		}
		w := httptest.NewRecorder()
		s.h.ServeHTTP(w, httptest.NewRequest("GET", "/api/video/"+bucket+"/shot.mp4/thumbnail?rev="+st.Revision, nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), jpg) {
			t.Fatal("expected original cached JPEG", w.Code)
		}
	}
	check("root")
	s.call("POST", "photos/shot.mp4/action?kind=video", `{"action":"liked"}`, 200, nil)
	check("liked")
	s.call("POST", "undo?kind=video", "", 200, nil)
	check("root")
	var status map[string]video.Status
	s.call("GET", "video/status?bucket=root&asset=metadata&name=shot.mp4", "", 200, &status)
	if status["shot.mp4"].State != "idle" {
		t.Fatal("browser details replaced FFprobe metadata")
	}
	if err := os.WriteFile(filepath.Join(s.root, "shot.mp4"), []byte("changed video"), 0600); err != nil {
		t.Fatal(err)
	}
	put(jpg, 409)
	var plan struct{ Missing map[string][]models.Photo }
	s.call("GET", "video/warmup", "", 200, &plan)
	if clips := plan.Missing["root"]; len(clips) != 1 || clips[0].Revision == rev {
		t.Fatal("missing updated poster", plan)
	}
	s.call("GET", "video/status?bucket=root&asset=thumbnail&name=shot.mp4", "", 200, &status)
	if status["shot.mp4"].State != "idle" {
		t.Fatal("reused stale thumbnail")
	}
	var usage video.Usage
	s.call("DELETE", "video/cache", "", 200, &usage)
	if usage.Bytes != 0 {
		t.Fatal(usage)
	}
}

func TestVideoWarmupScope(t *testing.T) {
	s := mixedShoot(t, "a.MOV", "liked/a.MOV", "shortlisted/short.mp4", "disliked/broken.mp4", "posting/edit.mkv", "sharing/shared.webm", "posted/final.mp4", "liked/b.jpg")
	var plan struct {
		Ready, Failed int
		Missing       map[models.Bucket][]models.Photo
	}
	s.call("GET", "video/warmup", "", 200, &plan)
	if len(plan.Missing) != 6 || plan.Ready != 0 || plan.Failed != 0 {
		t.Fatal(plan)
	}
	for _, bucket := range []models.Bucket{"root", "liked", "shortlisted", "disliked", "posting", "sharing"} {
		clips := plan.Missing[bucket]
		if len(clips) != 1 || clips[0].Revision == "" || clips[0].Name == "" {
			t.Fatal(bucket, clips)
		}
	}
	var usage video.Usage
	s.call("GET", "video/cache", "", 200, &usage)
	if usage.Bytes != 0 {
		t.Fatal("scan started processing", usage)
	}
}
