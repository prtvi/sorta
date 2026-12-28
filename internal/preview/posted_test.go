package preview

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPostedPreviewHasSeparateCache(t *testing.T) {
	root := t.TempDir()
	stamp := time.Unix(1700000000, 0)
	keyFor := func(bucket string) string {
		t.Helper()
		dir := filepath.Join(root, bucket)
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(dir, "frame.jpg")
		if err := os.WriteFile(src, []byte("same length"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(src, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		_, key, err := cachePath(root, src, SizeView)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	original := keyFor("posting")
	if keyFor("posted") == original {
		t.Fatal("posted edit reused original preview")
	}
	if keyFor("liked") != original {
		t.Fatal("classification changed original preview key")
	}
}
