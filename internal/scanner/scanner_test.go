package scanner_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/scanner"
)

func TestScanRootFindsSupportedFormats(t *testing.T) {
	dir := t.TempDir()
	files := []string{"a.JPG", "b.jpeg", "c.PNG", "d.webp", "e.HEIC", "f.heif", "g.txt", "h.gif"}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Classification dirs and nested files must be ignored.
	for _, sub := range []string{"liked", "shortlisted", "posting", "disliked", "sharing", "posted"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, sub, "nested.jpg"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "subdir", "deep.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same mod times → name tiebreaker (alphabetical) when EXIF is absent.
	same := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"a.JPG", "b.jpeg", "c.PNG", "d.webp", "e.HEIC", "f.heif"} {
		if err := os.Chtimes(filepath.Join(dir, name), same, same); err != nil {
			t.Fatal(err)
		}
	}

	photos, err := scanner.ScanRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 6 {
		t.Fatalf("expected 6 photos, got %d: %+v", len(photos), photos)
	}
	want := []string{"a.JPG", "b.jpeg", "c.PNG", "d.webp", "e.HEIC", "f.heif"}
	for i, w := range want {
		if photos[i].Name != w {
			t.Errorf("photos[%d]=%q want %q", i, photos[i].Name, w)
		}
		if photos[i].URL != "/photos/"+w {
			t.Errorf("url=%q", photos[i].URL)
		}
	}
}

func TestScanRootOrdersByCreationTime(t *testing.T) {
	dir := t.TempDir()
	files := []struct {
		name string
		at   time.Time
	}{
		{"newer.jpg", time.Date(2024, 6, 2, 10, 0, 0, 0, time.UTC)},
		{"older.jpg", time.Date(2024, 6, 1, 10, 0, 0, 0, time.UTC)},
		{"mid.jpg", time.Date(2024, 6, 1, 15, 0, 0, 0, time.UTC)},
	}
	for _, f := range files {
		path := filepath.Join(dir, f.name)
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, f.at, f.at); err != nil {
			t.Fatal(err)
		}
	}

	photos, err := scanner.ScanRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"older.jpg", "mid.jpg", "newer.jpg"}
	if len(photos) != len(want) {
		t.Fatalf("got %d photos, want %d", len(photos), len(want))
	}
	for i, w := range want {
		if photos[i].Name != w {
			t.Errorf("photos[%d]=%q want %q (order %+v)", i, photos[i].Name, w, photos)
		}
	}
}

func TestBytesInDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.ARW"), []byte("rawraw"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "liked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "liked", "nested.jpg"), []byte("xxxxxxxxxx"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := scanner.BytesInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := int64(5 + 6)
	if got != want {
		t.Fatalf("BytesInDir=%d want %d", got, want)
	}

	missing, err := scanner.BytesInDir(filepath.Join(dir, "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Fatalf("missing dir size=%d want 0", missing)
	}
}

func TestBytesInTree(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "liked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "liked", "nested.jpg"), []byte("xxxxxxxxxx"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".sorta", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".sorta", "cache", "x.jpg"), []byte("cached!!!!"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := scanner.BytesInTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := int64(5 + 10) // root + liked; .sorta skipped
	if got != want {
		t.Fatalf("BytesInTree=%d want %d", got, want)
	}
}

func TestIsSupportedImage(t *testing.T) {
	cases := map[string]bool{
		"x.jpg":  true,
		"x.JPEG": true,
		"x.Png":  true,
		"x.WEBP": true,
		"x.heic": true,
		"x.HEIF": true,
		"x.txt":  false,
		"x":      false,
	}
	for name, want := range cases {
		if got := scanner.IsSupportedImage(name); got != want {
			t.Errorf("IsSupportedImage(%q)=%v want %v", name, got, want)
		}
	}
}

func TestListImageNames(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.jpg", "b.PNG", "notes.txt", "skip.heic"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "liked"), 0o755); err != nil {
		t.Fatal(err)
	}
	names, err := scanner.ListImageNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 3 {
		t.Fatalf("got %v", names)
	}
}

func TestScanDeviceWithoutCaptureTime(t *testing.T) {
	// JPEG APP1 with two ASCII IFD entries, Make and Model, and no date.
	dir := t.TempDir()
	tiff := "II\x2a\x00\x08\x00\x00\x00\x02\x00" +
		"\x0f\x01\x02\x00\x05\x00\x00\x00\x26\x00\x00\x00" +
		"\x10\x01\x02\x00\x0a\x00\x00\x00\x2b\x00\x00\x00" +
		"\x00\x00\x00\x00SONY\x00ILCE-6400\x00"
	app1 := "Exif\x00\x00" + tiff
	jpeg := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(len(app1) + 2)}, app1...)
	jpeg = append(jpeg, 0xff, 0xd9)
	if err := os.WriteFile(filepath.Join(dir, "camera.jpg"), jpeg, 0600); err != nil {
		t.Fatal(err)
	}
	photos, err := scanner.ScanBucketDir(dir, "/photos/liked/")
	if err != nil || len(photos) != 1 || photos[0].Camera != "SONY ILCE-6400" || photos[0].TakenAt != "" {
		t.Fatalf("got %+v, %v", photos, err)
	}
}

func TestVideoCandidates(t *testing.T) {
	dir := t.TempDir()
	check := func(want int) []models.Photo {
		t.Helper()
		clips, err := scanner.ScanMedia(dir, "", models.VideoKind)
		if err != nil || len(clips) != want {
			t.Fatalf("clips %v, err %v", clips, err)
		}
		count, err := scanner.CountMedia(dir, models.VideoKind)
		if err != nil || count != want {
			t.Fatalf("count %d, err %v", count, err)
		}
		return clips
	}
	check(0)
	if err := os.Mkdir(filepath.Join(dir, "liked"), 0755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(100, 0)
	for _, name := range []string{"a.Mp4", "b.MOV", "c.m4v", "d.mkv", "e.avi", "f.webm", "g.MTS", "h.m2ts", "i.MXF", "ignored.mp4.bak", "liked/hidden.mov"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("clip"), 0644); err != nil {
			t.Fatal(err)
		}
		when := stamp
		if name == "i.MXF" {
			when = stamp.Add(-time.Second)
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	clips := check(9)
	if clips[0].Name != "i.MXF" || clips[1].Name != "a.Mp4" {
		t.Fatal(clips)
	}
	for _, clip := range clips {
		if clip.Kind != models.VideoKind || clip.Video == nil || clip.Video.SizeBytes == nil || *clip.Video.SizeBytes != 4 || clip.Camera != "" || clip.TakenAt != "" || clip.URL != "" {
			t.Fatal(clip)
		}
	}
	photos, err := scanner.ScanRoot(dir)
	if err != nil || len(photos) != 0 {
		t.Fatal(photos, err)
	}
}
