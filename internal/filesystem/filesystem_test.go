package filesystem_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prtvi/sorta/internal/filesystem"
	"github.com/prtvi/sorta/internal/models"
)

func TestNewStoreAndEnsureDirs(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureClassificationDirs(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"liked", "shortlisted", "posting", "disliked", "sharing", "posted"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.IsDir() {
			t.Fatalf("missing dir %s: %v", name, err)
		}
	}
}

func TestMoveBetweenBucketsRejectsPosted(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "liked", "a.jpg"), []byte("j"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "posted", "b.jpg"), []byte("j"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveBetweenBuckets("a.jpg", models.BucketLiked, models.BucketPosted); err == nil {
		t.Fatal("expected move into posted to fail")
	}
	if _, err := store.MoveBetweenBuckets("b.jpg", models.BucketPosted, models.BucketLiked); err == nil {
		t.Fatal("expected move out of posted to fail")
	}
}

func TestMoveToDislikedTakesARW(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "liked", "gone.jpg"), []byte("j"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "liked", "gone.ARW"), []byte("r"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := store.MoveBetweenBuckets("gone.jpg", models.BucketLiked, models.BucketDisliked)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "disliked", "gone.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "disliked", "gone.ARW")); err != nil {
		t.Fatalf("ARW should move to disliked: %v", err)
	}
	if _, err := store.UndoMove(*rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", "gone.ARW")); err != nil {
		t.Fatal(err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	if _, err := filesystem.SanitizeFilename("../etc/passwd"); err == nil {
		t.Fatal("expected error for traversal")
	}
	if _, err := filesystem.SanitizeFilename("a/b.jpg"); err == nil {
		t.Fatal("expected error for slash")
	}
	got, err := filesystem.SanitizeFilename("DSC0001.JPG")
	if err != nil || got != "DSC0001.JPG" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestMoveAndUndo(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureClassificationDirs(); err != nil {
		t.Fatal(err)
	}
	name := "DSC0001.JPG"
	src := filepath.Join(dir, name)
	if err := os.WriteFile(src, []byte("photo"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := store.MoveToClassification(name, models.ActionLiked)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source should be gone")
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", name)); err != nil {
		t.Fatal(err)
	}

	restored, err := store.UndoMove(*rec)
	if err != nil {
		t.Fatal(err)
	}
	if restored != name {
		t.Fatalf("restored name %q", restored)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal(err)
	}
}

func TestMoveBetweenBuckets(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "liked", "a.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := store.MoveBetweenBuckets("a.jpg", models.BucketLiked, models.BucketSharing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sharing", "a.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UndoMove(*rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", "a.jpg")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveToRoot(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "disliked", "b.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveBetweenBuckets("b.jpg", models.BucketDisliked, models.BucketRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.jpg")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveConflictUsesUniqueName(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "liked", "a.jpg"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := store.MoveToClassification("a.jpg", models.ActionLiked)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Filename != "a (1).jpg" {
		t.Fatalf("expected unique name, got %q", rec.Filename)
	}
	data, err := os.ReadFile(filepath.Join(dir, "liked", "a.jpg"))
	if err != nil || string(data) != "old" {
		t.Fatalf("overwrote existing file")
	}
}

func TestMoveMissingFile(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	_, err = store.MoveToClassification("missing.jpg", models.ActionDisliked)
	if !os.IsNotExist(err) {
		t.Fatalf("expected not exist, got %v", err)
	}
}

func TestResolveRejectsEscape(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResolveInRoot(".."); err == nil {
		t.Fatal("expected error")
	}
	if _, err := store.ResolveInRoot("../../etc/passwd"); err == nil {
		t.Fatal("expected error")
	}
}

func TestMultipleUndoOrder(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()

	actions := []struct {
		name   string
		action models.PhotoAction
	}{
		{"A.jpg", models.ActionLiked},
		{"B.jpg", models.ActionDisliked},
		{"C.jpg", models.ActionSharing},
	}
	var stack []models.ActionRecord
	for _, a := range actions {
		if err := os.WriteFile(filepath.Join(dir, a.name), []byte(a.name), 0o644); err != nil {
			t.Fatal(err)
		}
		rec, err := store.MoveToClassification(a.name, a.action)
		if err != nil {
			t.Fatal(err)
		}
		stack = append(stack, *rec)
	}

	for i := len(stack) - 1; i >= 0; i-- {
		name, err := store.UndoMove(stack[i])
		if err != nil {
			t.Fatal(err)
		}
		if name != actions[i].name {
			t.Fatalf("undo got %q want %q", name, actions[i].name)
		}
		if _, err := os.Stat(filepath.Join(dir, actions[i].name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMoveTakesARWCompanion(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()

	jpg := "DSC0001.JPG"
	arw := "DSC0001.ARW"
	if err := os.WriteFile(filepath.Join(dir, jpg), []byte("jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, arw), []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := store.MoveToClassification(jpg, models.ActionLiked)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Companions) != 1 {
		t.Fatalf("expected 1 companion, got %d", len(rec.Companions))
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", jpg)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", arw)); err != nil {
		t.Fatalf("ARW should have moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, arw)); !os.IsNotExist(err) {
		t.Fatal("ARW should be gone from root")
	}

	if _, err := store.UndoMove(*rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, jpg)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, arw)); err != nil {
		t.Fatalf("ARW should be restored: %v", err)
	}
}

func TestMoveARWCompanionUsesConflictStem(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()

	if err := os.WriteFile(filepath.Join(dir, "liked", "a.jpg"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.ARW"), []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := store.MoveToClassification("a.jpg", models.ActionLiked)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Filename != "a (1).jpg" {
		t.Fatalf("expected unique jpg name, got %q", rec.Filename)
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", "a (1).ARW")); err != nil {
		t.Fatalf("ARW should share conflict stem: %v", err)
	}
}

func TestMoveBetweenBucketsTakesARW(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "liked", "shot.jpg"), []byte("j"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "liked", "shot.arw"), []byte("r"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := store.MoveBetweenBuckets("shot.jpg", models.BucketLiked, models.BucketSharing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sharing", "shot.jpg")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sharing", "shot.arw")); err != nil {
		t.Fatalf("lowercase .arw should move: %v", err)
	}
	if _, err := store.UndoMove(*rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "liked", "shot.arw")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveWithoutARWStillWorks(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	if err := os.WriteFile(filepath.Join(dir, "solo.jpg"), []byte("j"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := store.MoveToClassification("solo.jpg", models.ActionDisliked)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Companions) != 0 {
		t.Fatalf("unexpected companions: %+v", rec.Companions)
	}
}

func TestListLibraryBucket(t *testing.T) {
	dir := t.TempDir()
	store, err := filesystem.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.EnsureClassificationDirs()
	_ = os.WriteFile(filepath.Join(dir, "liked", "z.jpg"), []byte("z"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "liked", "a.jpg"), []byte("a"), 0o644)
	same := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	_ = os.Chtimes(filepath.Join(dir, "liked", "z.jpg"), same, same)
	_ = os.Chtimes(filepath.Join(dir, "liked", "a.jpg"), same, same)
	photos, err := store.ListLibraryBucket(models.BucketLiked)
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 2 || photos[0].Name != "a.jpg" {
		t.Fatalf("%+v", photos)
	}
	if photos[0].URL != "/photos/liked/a.jpg" {
		t.Fatalf("url %s", photos[0].URL)
	}
}

func TestPairCollisionAndUndo(t *testing.T) {
	root := t.TempDir()
	store, err := filesystem.NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureClassificationDirs(); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a.JPG", "a.ARW", "a.MOV", "liked/a.ARW"} {
		write(name)
	}
	rec, err := store.MoveBetweenBuckets("a.JPG", models.BucketRoot, models.BucketLiked)
	if err != nil || rec.Filename != "a (1).JPG" {
		t.Fatal(rec, err)
	}
	write("a.JPG")
	write("a (1).ARW")
	if err := os.Rename(rec.Companions[0].Destination, filepath.Join(root, "held")); err != nil {
		t.Fatal(err)
	}
	if _, err = store.UndoMove(*rec); err == nil {
		t.Fatal("split incomplete pair")
	}
	if err := os.Rename(filepath.Join(root, "held"), rec.Companions[0].Destination); err != nil {
		t.Fatal(err)
	}
	if name, err := store.UndoMove(*rec); err != nil || name != "a (2).JPG" {
		t.Fatal(name, err)
	}
	for name, want := range map[string]string{"a (2).ARW": "a.ARW", "a (2).JPG": "a.JPG", "a (1).ARW": "a (1).ARW", "liked/a.ARW": "liked/a.ARW", "a.MOV": "a.MOV"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatal(name, err)
		}
	}
}

func TestLinkedBucketRejected(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	s, err := filesystem.NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "x.mov"), []byte("movie"), 0600); err != nil {
		t.Fatal(err)
	}
	rec, err := s.MoveBetweenBuckets("x.mov", models.BucketRoot, models.BucketLiked)
	if err != nil {
		t.Fatal(err)
	}
	liked := filepath.Join(root, "liked")
	if err := os.Rename(liked, filepath.Join(other, "saved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "saved"), liked); err != nil {
		t.Skip(err)
	}
	if _, err = s.UndoMove(*rec); err == nil {
		t.Fatal("undo followed linked bucket")
	}
	if _, err = s.MoveBetweenBuckets("x.mov", models.BucketLiked, models.BucketRoot); err == nil {
		t.Fatal("linked source")
	}
	if err := os.WriteFile(filepath.Join(root, "y.jpg"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MoveBetweenBuckets("y.jpg", models.BucketRoot, models.BucketLiked); err == nil {
		t.Fatal("linked destination")
	}
}

func TestUnpairedPhotoAvoidsUnrelatedRaw(t *testing.T) {
	root := t.TempDir()
	store, err := filesystem.NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureClassificationDirs(); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("solo.jpg")
	write("liked/SOLO.arw")
	write("liked/solo (1).ARW")
	first, err := store.MoveBetweenBuckets("solo.jpg", models.BucketRoot, models.BucketLiked)
	if err != nil || first.Filename != "solo (2).jpg" {
		t.Fatal(first, err)
	}
	second, err := store.MoveBetweenBuckets(first.Filename, models.BucketLiked, models.BucketSharing)
	if err != nil || len(second.Companions) != 0 {
		t.Fatal(second, err)
	}
	if _, err = store.UndoMove(*second); err != nil {
		t.Fatal(err)
	}
	write("solo.ARW")
	name, err := store.UndoMove(*first)
	if err != nil || name != "solo (1).jpg" {
		t.Fatal(name, err)
	}
	for _, path := range []string{"liked/SOLO.arw", "liked/solo (1).ARW", "solo.ARW"} {
		if data, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(data) != path {
			t.Fatal(path, err)
		}
	}
}
