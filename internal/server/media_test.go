package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/meta"
	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/server"
)

type shoot struct {
	t    *testing.T
	root string
	h    http.Handler
}

func mixedShoot(t *testing.T, files ...string) shoot {
	s, dir := setup(t)
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return shoot{t, dir, s.Handler()}
}

func (s shoot) call(method, path, body string, status int, out any) {
	s.t.Helper()
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, httptest.NewRequest(method, "/api/"+path, strings.NewReader(body)))
	if w.Code != status {
		s.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s shoot) check(paths ...string) {
	s.t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(filepath.Join(s.root, path)); err != nil {
			s.t.Fatal(err)
		}
	}
}

func TestMediaListsAndPosting(t *testing.T) {
	s := mixedShoot(t, "A.MOV", "liked/B.MP4", "posting/C.jpg", "posting/C.mov", "posted/c.MP4", "posted/A.JPG")
	var photos, clips models.PhotosResponse
	s.call("GET", "photos", "", 200, &photos)
	s.call("GET", "photos?kind=video", "", 200, &clips)
	if len(photos.Photos) != 3 || photos.Stats.Total != 5 || len(clips.Photos) != 1 || clips.Stats.Total != 4 || clips.Stats.Liked != 1 || clips.Stats.Posted != 1 {
		t.Fatalf("%+v %+v", photos, clips)
	}
	for _, kind := range []string{"photo", "video", "photo"} {
		var list models.LibraryResponse
		s.call("GET", "library/root?kind="+kind, "", 200, &list)
		if len(list.Photos) == 0 || string(list.Photos[0].Kind) != kind || len(list.Singles) != len(list.Photos) {
			t.Fatalf("%+v", list)
		}
		var status struct{ Matches map[string]string }
		s.call("GET", "posting-status?kind="+kind, "", 200, &status)
		if len(status.Matches) != 1 || kind == "photo" && status.Matches["C.jpg"] != "" || kind == "video" && status.Matches["C.mov"] != "c.MP4" {
			t.Fatal(status)
		}
	}
	for _, path := range []string{"photos?kind=all", "stats?kind=video&kind=photo", "photos/A.MOV/exif", "photos/A.MOV/exif?kind=video", "preview/status?kind=video"} {
		s.call("GET", path, "", 400, nil)
	}
	s.call("POST", "export?kind=video", "{}", 400, nil)
	s.call("POST", "photos/A.MOV/action", `{"action":"liked"}`, 400, nil)
	s.call("POST", "photos/move?kind=video", `{"filename":"A.jpg","from":"root","to":"liked"}`, 400, nil)
	s.check("A.MOV", "A.jpg")
}

func TestMediaUndoResetAndCompanions(t *testing.T) {
	s := mixedShoot(t, "A.ARW", "A.MOV", "posted/Z.mov")
	s.call("POST", "photos/A.MOV/action?kind=video", `{"action":"liked"}`, 200, nil)
	s.check("liked/A.MOV", "A.jpg", "A.ARW")
	s.call("POST", "photos/A.jpg/action", `{"action":"liked"}`, 200, nil)
	s.check("liked/A.MOV", "liked/A.jpg", "liked/A.ARW")
	s.call("POST", "photos/reset-unclassified?kind=video", "", 200, nil)
	s.check("A.MOV", "liked/A.jpg", "liked/A.ARW", "posted/Z.mov")
	s.call("POST", "photos/reset-unclassified", "", 200, nil)
	s.check("A.MOV", "A.jpg", "A.ARW")
	s.call("POST", "undo?kind=video", "", 200, nil)
	s.check("liked/A.MOV", "A.jpg", "A.ARW")
	s.call("POST", "undo", "", 200, nil)
	s.check("liked/A.MOV", "liked/A.jpg", "liked/A.ARW")
	s.call("POST", "undo?kind=video", "", 200, nil)
	s.check("A.MOV", "liked/A.jpg", "liked/A.ARW")
	s.call("POST", "undo", "", 200, nil)
	s.check("A.MOV", "A.jpg", "A.ARW", "posted/Z.mov")
}

func TestMediaBulkValidationAndPartialUndo(t *testing.T) {
	s := mixedShoot(t, "A.ARW", "A.MOV", "B.mp4", "posted/Z.mov")
	for _, bad := range []string{`{"filename":"A.jpg","from":"root"}`, `{"filename":"Z.mov","from":"posted"}`} {
		s.call("POST", "photos/move-bulk?kind=video", `{"photos":[{"filename":"A.MOV","from":"root"},`+bad+`],"to":"liked"}`, 400, nil)
		s.check("A.MOV", "A.jpg", "A.ARW", "posted/Z.mov")
	}
	var list models.PhotosResponse
	s.call("GET", "photos?kind=video", "", 200, &list)
	batch := models.BulkMoveRequest{To: models.BucketLiked}
	for _, clip := range list.Photos {
		batch.Photos = append(batch.Photos, models.BulkMoveItem{Filename: clip.Name, From: models.BucketRoot, Revision: clip.Revision})
	}
	submit := func(status int) models.BulkMoveResponse {
		t.Helper()
		body, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		var result models.BulkMoveResponse
		s.call("POST", "photos/move-bulk?kind=video", string(body), status, &result)
		return result
	}
	last := &batch.Photos[1]
	rev := last.Revision
	last.Revision = ""
	submit(400)
	last.Revision = "stale"
	submit(409)
	s.check("A.MOV", "B.mp4")
	last.Revision = rev
	if res := submit(200); !res.Success || res.MovedCount != 2 {
		t.Fatal(res)
	}
	s.check("liked/A.MOV", "liked/B.mp4", "A.ARW", "A.jpg")
	// The last member is undone first. Its absence must not block earlier ones.
	missing := filepath.Join(s.root, "liked", last.Filename)
	held := filepath.Join(s.root, "held")
	if err := os.Rename(missing, held); err != nil {
		t.Fatal(err)
	}
	var partial models.UndoResponse
	s.call("POST", "undo?kind=video", "", 200, &partial)
	if partial.Success || partial.Count != 1 || len(partial.Photos) != 1 || partial.Photos[0].Name != batch.Photos[0].Filename || len(partial.Failures) != 1 || partial.Failures[0].Code != "FILE_MISSING" || partial.Failures[0].Filename != last.Filename || partial.Stats == nil || partial.Stats.Root != 1 {
		t.Fatal(partial)
	}
	if err := os.Rename(held, missing); err != nil {
		t.Fatal(err)
	}
	var retry models.UndoResponse
	s.call("POST", "undo?kind=video", "", 200, &retry)
	if !retry.Success || retry.Count != 1 || retry.Photo != last.Filename {
		t.Fatal(retry)
	}
	s.check("A.MOV", "B.mp4", "A.ARW", "A.jpg")
}

func TestMediaFavoriteCollision(t *testing.T) {
	s := mixedShoot(t, "A.mov", "liked/A.mov")
	s.call("PUT", "photos/A.mov/star?kind=video", `{"starred":true}`, 200, nil)
	s.call("PUT", "photos/A.jpg/star", `{"starred":true}`, 200, nil)
	var res models.ActionResponse
	s.call("POST", "photos/A.mov/action?kind=video", `{"action":"liked"}`, 200, &res)
	if res.Destination != "A (1).mov" {
		t.Fatal(res)
	}
	check := func(path, name string) {
		var fav models.FavoritesState
		s.call("GET", path, "", 200, &fav)
		if len(fav.Names) != 1 || fav.Names[0] != name {
			t.Fatal(fav)
		}
	}
	check("favorites?kind=video", res.Destination)
	check("favorites", "A.jpg")
	s.call("POST", "undo?kind=video", "", 200, nil)
	check("favorites?kind=video", "A.mov")
	s.check("A.mov", "liked/A.mov")
}

func TestLegacyMediaSessionRestart(t *testing.T) {
	srv, dir := setup(t)
	if err := os.MkdirAll(filepath.Dir(meta.Path(dir)), 0755); err != nil {
		t.Fatal(err)
	}
	legacy := `{"session":{"mode":"cull","lastPhoto":"A.jpg","lastBucket":"root"},"favorites":{"names":["A.jpg"]},"warmDone":{"root":{"fp":"legacy","total":3}}}`
	if err := os.WriteFile(meta.Path(dir), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	s := shoot{t, dir, srv.Handler()}
	var old models.SessionState
	s.call("GET", "session", "", 200, &old)
	if old.LastPhoto != "A.jpg" {
		t.Fatal(old)
	}
	s.call("PUT", "session?kind=video&activate=1", `{"mode":"library","lastPhoto":"B.mov","lastBucket":"liked"}`, 200, nil)
	s.call("PUT", "session", `{"mode":"cull","lastPhoto":"B.jpg","lastBucket":"root"}`, 200, nil)
	s.h = server.New(srv.Store).Handler()
	for path, name := range map[string]string{"session": "B.jpg", "session?kind=video": "B.mov"} {
		var st struct {
			models.SessionState
			LastKind string
		}
		s.call("GET", path, "", 200, &st)
		if st.LastKind != "video" || st.LastPhoto != name {
			t.Fatal(st)
		}
	}
	f, err := meta.Read(dir)
	if err != nil || len(f.Favorites.Names) != 1 || f.WarmDone["root"].FP != "legacy" {
		t.Fatal(f, err)
	}
}

func TestStartupKind(t *testing.T) {
	for _, tc := range []struct {
		name       string
		files      []string
		last, want models.MediaKind
	}{
		{"empty", nil, models.PhotoKind, models.PhotoKind},
		{"emptied shoot", nil, models.VideoKind, models.PhotoKind},
		{"only classified clips", []string{"liked/one.MOV"}, models.PhotoKind, models.VideoKind},
		{"only posted photos", []string{"posted/one.jpg"}, models.VideoKind, models.PhotoKind},
		{"mixed", []string{"a.jpg", "posted/one.mov"}, models.VideoKind, models.VideoKind},
		{"mixed photo preference", []string{"a.mp4", "sharing/one.jpg"}, models.PhotoKind, models.PhotoKind},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store, err := filesystem.NewStore(root)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.EnsureClassificationDirs(); err != nil {
				t.Fatal(err)
			}
			for _, file := range tc.files {
				if err := os.WriteFile(filepath.Join(root, file), []byte("test"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s := shoot{t, root, server.New(store).Handler()}
			s.call("PUT", "session", `{"mode":"cull","lastPhoto":"photo.jpg","lastBucket":"root"}`, 200, nil)
			path := "session?kind=video"
			if tc.last == models.VideoKind {
				path += "&activate=1"
			}
			s.call("PUT", path, `{"mode":"library","lastPhoto":"clip.mov","lastBucket":"liked"}`, 200, nil)
			s.h = server.New(store).Handler()
			var got struct {
				models.SessionState
				LastKind models.MediaKind
			}
			s.call("GET", "session?startup=1", "", 200, &got)
			if got.LastKind != tc.want || (tc.want == models.VideoKind && got.LastPhoto != "clip.mov") || (tc.want == models.PhotoKind && got.LastPhoto != "photo.jpg") {
				t.Fatalf("wrong startup view: %+v", got)
			}
		})
	}
}

func TestVideoPostingRefreshWithMultipleEdits(t *testing.T) {
	s := mixedShoot(t, "posting/A.MOV", "posting/B.mp4", "posting/B.jpg",
		"posted/a.mp4", "posted/a.m4v", "posted/B.png")
	check := func(wantPosted, wantFiles int) {
		t.Helper()
		var status struct {
			Matches     map[string]string
			PostedCount int
		}
		s.call("GET", "posting-status?kind=video", "", 200, &status)
		matched := 0
		for _, edit := range status.Matches {
			if edit != "" {
				matched++
			}
		}
		if len(status.Matches) != 2 || matched != wantPosted || status.PostedCount != wantFiles {
			t.Fatalf("unexpected video matches: %+v", status)
		}
		var photos struct{ Matches map[string]string }
		s.call("GET", "posting-status?kind=photo", "", 200, &photos)
		if len(photos.Matches) != 1 || photos.Matches["B.jpg"] != "B.png" {
			t.Fatal(photos)
		}
	}
	check(1, 2)
	// A Finder rename changes the match without changing the archive file count.
	posted := filepath.Join(s.root, "posted")
	if err := os.Rename(filepath.Join(posted, "a.m4v"), filepath.Join(posted, "b.m4v")); err != nil {
		t.Fatal(err)
	}
	check(2, 2)
	s.call("POST", "photos/move?kind=video", `{"filename":"b.m4v","from":"posted","to":"liked"}`, 400, nil)
	s.call("POST", "photos/move?kind=video", `{"filename":"B.mp4","from":"posting","to":"posted"}`, 400, nil)
	s.check("posted/b.m4v", "posting/B.mp4")
}

func TestCommittedMoveWithUnreadableStats(t *testing.T) {
	s := mixedShoot(t, "x.mov")
	if err := os.Rename(filepath.Join(s.root, "sharing"), filepath.Join(s.root, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, "sharing"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var result models.MoveResponse
	s.call("POST", "photos/move?kind=video", `{"filename":"x.mov","from":"root","to":"liked"}`, 200, &result)
	if !result.Success || result.Stats != nil {
		t.Fatal(result)
	}
	var undo models.UndoResponse
	s.call("POST", "undo?kind=video", "", 200, &undo)
	if !undo.Success || undo.Stats != nil {
		t.Fatal(undo)
	}
	if data, err := os.ReadFile(filepath.Join(s.root, "x.mov")); err != nil || string(data) != "x.mov" {
		t.Fatal(err)
	}
}

func TestStaleVideoDecision(t *testing.T) {
	s := mixedShoot(t, "A.mov")
	var list models.PhotosResponse
	s.call("GET", "photos?kind=video", "", 200, &list)
	rev := list.Photos[0].Revision
	if rev == "" {
		t.Fatal("no revision")
	}
	if err := os.WriteFile(filepath.Join(s.root, "A.mov"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	s.call("POST", "photos/move?kind=video&rev="+rev, `{"filename":"A.mov","from":"root","to":"liked"}`, 409, nil)
	s.call("POST", "photos/A.mov/action?kind=video&rev="+rev, `{"action":"liked"}`, 409, nil)
	s.check("A.mov")
}

func TestUndoRejectsReplacedOriginalOrCompanion(t *testing.T) {
	for _, name := range []string{"frame.jpg", "frame.ARW", "frame.mov"} {
		t.Run(name, func(t *testing.T) {
			s := mixedShoot(t, "frame.jpg", "frame.ARW", "frame.mov")
			primary, query := "frame.jpg", ""
			if name == "frame.mov" {
				primary, query = name, "?kind=video"
			}
			s.call("POST", "photos/"+primary+"/action"+query, `{"action":"liked"}`, 200, nil)
			dest := filepath.Join(s.root, "liked", name)
			old := dest + ".old"
			info, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(dest, old); err != nil {
				t.Fatal(err)
			}
			// Same size and timestamps, distinct filesystem identity.
			if err = os.WriteFile(dest, []byte(strings.Repeat("X", len(name))), 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.Chtimes(dest, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			var res models.UndoResponse
			s.call("POST", "undo"+query, "", 200, &res)
			if res.Success || res.Count != 0 || len(res.Failures) != 1 || res.Failures[0].Code != "FILE_CHANGED" {
				t.Fatal(res)
			}
			s.check("liked/"+primary, "liked/"+name)
			if primary == "frame.jpg" {
				s.check("liked/frame.ARW")
			}
			if err = os.Rename(dest, dest+".replacement"); err != nil {
				t.Fatal(err)
			}
			if err = os.Rename(old, dest); err != nil {
				t.Fatal(err)
			}
			var retry models.UndoResponse
			s.call("POST", "undo"+query, "", 200, &retry)
			if !retry.Success || retry.Count != 1 {
				t.Fatal(retry)
			}
			s.check("frame.jpg", "frame.mov", "frame.ARW")
		})
	}
}

func TestPhotoBulkPartialMoveAndUndo(t *testing.T) {
	s := mixedShoot(t, "one.jpg", "two.jpg", "two.ARW")
	var moved models.BulkMoveResponse
	s.call("POST", "photos/move-bulk", `{"photos":[{"filename":"one.jpg","from":"root"},{"filename":"two.jpg","from":"root"},{"filename":"absent.jpg","from":"root"}],"to":"liked"}`, 200, &moved)
	if moved.MovedCount != 2 || moved.FailedCount != 1 {
		t.Fatal(moved)
	}
	if err := os.WriteFile(filepath.Join(s.root, "liked/one.jpg"), []byte("edited after move"), 0600); err != nil {
		t.Fatal(err)
	}
	var undo models.UndoResponse
	s.call("POST", "undo", "", 200, &undo)
	if undo.Success || undo.Count != 1 || undo.Photo != "two.jpg" || len(undo.Failures) != 1 || undo.Failures[0].Filename != "one.jpg" {
		t.Fatal(undo)
	}
	s.check("two.jpg", "two.ARW", "liked/one.jpg")
}
