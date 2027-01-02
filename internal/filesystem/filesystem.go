package filesystem

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/prtvi/sorta/internal/models"
	"github.com/prtvi/sorta/internal/scanner"
)

// ClassificationDirs are created under the working directory at startup.
var ClassificationDirs = []string{"liked", "shortlisted", "posting", "sharing", "disliked", "posted"}

// Store performs safe filesystem operations constrained to a root directory.
type Store struct {
	Root string
}

// ExpandPath resolves ~ and returns an absolute path.
func ExpandPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home: %w", err)
		}
		if path == "~" {
			path = home
		} else if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
			path = filepath.Join(home, path[2:])
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	return abs, nil
}

// NewStore validates root and returns a Store.
func NewStore(root string) (*Store, error) {
	abs, err := ExpandPath(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("stat path: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a directory: %s", abs)
	}
	return &Store{Root: abs}, nil
}

// EnsureClassificationDirs creates liked/, shortlisted/, posting/, sharing/, disliked/, and posted/ if missing.
func (s *Store) EnsureClassificationDirs() error {
	for _, name := range ClassificationDirs {
		dir := filepath.Join(s.Root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", name, err)
		}
	}
	return nil
}

// SanitizeFilename rejects path separators and traversal segments.
// The browser must never be able to escape the working directory.
func SanitizeFilename(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty filename")
	}
	if strings.Contains(name, "/") || strings.Contains(name, "\\") {
		return "", fmt.Errorf("invalid filename")
	}
	if name == "." || name == ".." {
		return "", fmt.Errorf("invalid filename")
	}
	cleaned := filepath.Base(name)
	if cleaned != name {
		return "", fmt.Errorf("invalid filename")
	}
	return cleaned, nil
}

// ResolveInRoot joins name under root and ensures the result stays inside root.
func (s *Store) ResolveInRoot(name string) (string, error) {
	safe, err := SanitizeFilename(name)
	if err != nil {
		return "", err
	}
	full := filepath.Join(s.Root, safe)
	rel, err := filepath.Rel(s.Root, full)
	if err != nil {
		return "", fmt.Errorf("invalid path")
	}
	if strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("path escapes root")
	}
	return full, nil
}

// Validate both sides at mutation time, including when a bucket has been
// replaced since the original move. The selected shoot root may itself be a link.
func (s *Store) checkMovePath(path string, bucket models.Bucket) error {
	dir, err := s.BucketDir(bucket)
	if err != nil || !bucket.Movable() || filepath.Dir(path) != dir {
		return fmt.Errorf("invalid move path")
	}
	if bucket != models.BucketRoot {
		fi, err := os.Lstat(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && !fi.IsDir() {
			return fmt.Errorf("classification bucket must be a real directory")
		}
	}
	return nil
}

// Choose one stem for both files before changing either. Lstat treats
// dangling links as occupied, unlike Stat.
func (s *Store) movePair(src, target, raw, rawTarget string) (string, string, error) {
	// Constrain renames even if an external process swaps a parent directory
	// between validation and the move.
	root, err := os.OpenRoot(s.Root)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	rename := func(from, to string) error {
		old, err := filepath.Rel(s.Root, from)
		if err != nil {
			return err
		}
		next, err := filepath.Rel(s.Root, to)
		if err != nil {
			return err
		}
		return root.Rename(old, next)
	}
	// Companion discovery is case-insensitive, even on case-sensitive volumes.
	// Check every proposed suffix against the same set of RAW stems.
	var reserved map[string]bool
	if scanner.IsSupportedImage(target) {
		entries, err := os.ReadDir(filepath.Dir(target))
		if err != nil {
			return "", "", err
		}
		reserved = make(map[string]bool)
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() && strings.EqualFold(filepath.Ext(name), ".arw") {
				reserved[strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))] = true
			}
		}
	}
	ext := filepath.Ext(target)
	stem := strings.TrimSuffix(target, ext)
	for i := 0; i < 10000; i++ {
		suffix := ""
		if i > 0 {
			suffix = fmt.Sprintf(" (%d)", i)
		}
		if reserved != nil && reserved[strings.ToUpper(filepath.Base(stem)+suffix)] {
			continue
		}
		dest := stem + suffix + ext
		companion := ""
		if raw != "" {
			companion = strings.TrimSuffix(rawTarget, filepath.Ext(rawTarget)) + suffix + filepath.Ext(rawTarget)
		}
		occupied := false
		for _, path := range []string{dest, companion} {
			if path == "" {
				continue
			}
			if _, err := os.Lstat(path); err == nil {
				occupied = true
				break
			} else if !os.IsNotExist(err) {
				return "", "", err
			}
		}
		if occupied {
			continue
		}
		if err := rename(src, dest); err != nil {
			return "", "", err
		}
		if raw != "" {
			if err := rename(raw, companion); err != nil {
				if rollback := rename(dest, src); rollback != nil {
					return "", "", fmt.Errorf("sidecar move failed (%v), rollback failed: %w", err, rollback)
				}
				return "", "", err
			}
		}
		return dest, companion, nil
	}
	return "", "", fmt.Errorf("could not find unique destination name")
}

// MoveToClassification moves a root-level photo into liked|disliked|sharing.
// Returns the ActionRecord needed for undo.
func (s *Store) MoveToClassification(filename string, action models.PhotoAction) (*models.ActionRecord, error) {
	return s.MoveBetweenBuckets(filename, models.BucketRoot, action.ToBucket())
}

// ResolveInBucket resolves a filename inside a bucket under the working root.
func (s *Store) ResolveInBucket(bucket models.Bucket, name string) (string, error) {
	if !bucket.Valid() {
		return "", fmt.Errorf("invalid bucket")
	}
	safe, err := SanitizeFilename(name)
	if err != nil {
		return "", err
	}
	var full string
	if bucket == models.BucketRoot {
		full = filepath.Join(s.Root, safe)
	} else {
		full = filepath.Join(s.Root, string(bucket), safe)
	}
	rel, err := filepath.Rel(s.Root, full)
	if err != nil {
		return "", fmt.Errorf("invalid path")
	}
	if strings.HasPrefix(rel, "..") || rel == ".." {
		return "", fmt.Errorf("path escapes root")
	}
	// Disallow accessing .sorta via crafted names (already sanitized to basename).
	if strings.HasPrefix(rel, ".sorta") {
		return "", fmt.Errorf("path escapes root")
	}
	return full, nil
}

// FindInLibrary locates a filename in root or any classification bucket.
func (s *Store) FindInLibrary(name string) (string, error) {
	for _, b := range []models.Bucket{
		models.BucketRoot,
		models.BucketLiked,
		models.BucketShortlisted,
		models.BucketPosting,
		models.BucketSharing,
		models.BucketDisliked,
		models.BucketPosted,
	} {
		path, err := s.ResolveInBucket(b, name)
		if err != nil {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", os.ErrNotExist
}

// BucketDir returns the absolute directory for a bucket.
func (s *Store) BucketDir(bucket models.Bucket) (string, error) {
	if !bucket.Valid() {
		return "", fmt.Errorf("invalid bucket")
	}
	if bucket == models.BucketRoot {
		return s.Root, nil
	}
	return filepath.Join(s.Root, string(bucket)), nil
}

// MoveBetweenBuckets moves a photo from one bucket to another using rename.
// Conflicts get a unique " (n)" suffix (existing V1 strategy — never overwrite).
// Matching Sony .ARW sidecars (same basename stem) move with the photo.
func (s *Store) MoveBetweenBuckets(filename string, from, to models.Bucket) (*models.ActionRecord, error) {
	if !from.Valid() || !to.Valid() {
		return nil, fmt.Errorf("invalid bucket")
	}
	if !from.Movable() || !to.Movable() {
		return nil, fmt.Errorf("posted bucket does not allow moves")
	}
	if from == to {
		return nil, fmt.Errorf("source and destination are the same")
	}

	src, err := s.ResolveInBucket(from, filename)
	if err != nil {
		return nil, err
	}
	if err := s.checkMovePath(src, from); err != nil {
		return nil, err
	}
	// Record the directory entry being renamed, including supported photo links.
	identity, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	info := identity
	if scanner.IsSupportedImage(filename) && identity.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(src)
		if err != nil {
			return nil, err
		}
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid media file")
	}
	destDir, err := s.BucketDir(to)
	if err != nil {
		return nil, err
	}
	target := filepath.Join(destDir, filepath.Base(src))
	if err := s.checkMovePath(target, to); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, err
	}
	var raw string
	var rawIdentity os.FileInfo
	if scanner.IsSupportedImage(filename) {
		raw, err = findARWCompanion(src)
		if err != nil {
			return nil, err
		}
		if raw != "" {
			rawIdentity, err = os.Lstat(raw)
			if err != nil {
				return nil, err
			}
		}
	}
	rawTarget := strings.TrimSuffix(target, filepath.Ext(target)) + filepath.Ext(raw)
	dest, companion, err := s.movePair(src, target, raw, rawTarget)
	if err != nil {
		return nil, err
	}
	var companions []models.CompanionMove
	if raw != "" {
		companions = []models.CompanionMove{{OriginalPath: raw, Destination: companion, Identity: rawIdentity}}
	}

	action := models.PhotoAction(to)
	if to == models.BucketRoot {
		action = ""
	}

	return &models.ActionRecord{
		Identity:     identity,
		Filename:     filepath.Base(dest),
		OriginalPath: src,
		Destination:  dest,
		Action:       action,
		FromBucket:   from,
		ToBucket:     to,
		Companions:   companions,
	}, nil
}

// findARWCompanion returns the path of a same-stem .ARW sidecar next to src, or "".
func findARWCompanion(src string) (string, error) {
	if strings.EqualFold(filepath.Ext(src), ".arw") {
		return "", nil
	}
	dir := filepath.Dir(src)
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.EqualFold(filepath.Ext(name), ".arw") {
			continue
		}
		compStem := strings.TrimSuffix(name, filepath.Ext(name))
		if strings.EqualFold(compStem, stem) {
			return filepath.Join(dir, name), nil
		}
	}
	return "", nil
}

// ListBucketImagePaths returns absolute paths of supported images in a bucket.
// Skips EXIF reads — used for preview cache warmup.
func (s *Store) ListBucketImagePaths(bucket models.Bucket) ([]string, error) {
	if !bucket.LibraryBucket() {
		return nil, fmt.Errorf("invalid library bucket")
	}
	dir, err := s.BucketDir(bucket)
	if err != nil {
		return nil, err
	}
	names, err := scanner.ListImageNames(dir)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		paths = append(paths, filepath.Join(dir, name))
	}
	return paths, nil
}

// ListLibraryBucket returns photos in a bucket (root|liked|shortlisted|posting|sharing|disliked|posted).
func (s *Store) ListLibraryBucket(bucket models.Bucket) ([]models.Photo, error) {
	return s.ListMedia(bucket, models.PhotoKind)
}

func photoPrefix(bucket models.Bucket) string {
	if bucket == models.BucketRoot {
		return "/photos/"
	}
	return "/photos/" + string(bucket) + "/"
}

func (s *Store) ListMedia(bucket models.Bucket, kind models.MediaKind) ([]models.Photo, error) {
	dir, err := s.BucketDir(bucket)
	if err != nil {
		return nil, err
	}
	return scanner.ScanMedia(dir, photoPrefix(bucket), kind)
}

// BucketDirSize returns the total byte size of regular files in a bucket directory
// (non-recursive; sidecars like .ARW are included). For root/Unclassified this is
// only files in the working root — not classification subdirs. Cull uses the
// cumulative tree size via CollectStats.RootDirSizeBytes instead.
func (s *Store) BucketDirSize(bucket models.Bucket) (int64, error) {
	if !bucket.LibraryBucket() {
		return 0, fmt.Errorf("invalid library bucket")
	}
	dir, err := s.BucketDir(bucket)
	if err != nil {
		return 0, err
	}
	return scanner.BytesInDir(dir)
}

// ErrUndoChanged means the original or its companion no longer matches the move record.
var ErrUndoChanged = errors.New("file changed since move")

func checkIdentity(path string, original os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if original == nil || !os.SameFile(original, current) || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return ErrUndoChanged
	}
	return nil
}

// UndoMove restores a previously moved file to its original path.
// If the original name is taken, a unique name is chosen.
// Resolve collisions for the recorded pair together before restoring it.
func (s *Store) UndoMove(rec models.ActionRecord) (string, error) {
	if err := s.checkMovePath(rec.Destination, rec.ToBucket); err != nil {
		return "", err
	}
	if err := s.checkMovePath(rec.OriginalPath, rec.FromBucket); err != nil {
		return "", err
	}
	if err := checkIdentity(rec.Destination, rec.Identity); err != nil {
		return "", err
	}
	var raw, rawTarget string
	if len(rec.Companions) > 1 {
		return "", fmt.Errorf("unexpected companions")
	}
	if len(rec.Companions) == 1 {
		c := rec.Companions[0]
		if err := s.checkMovePath(c.Destination, rec.ToBucket); err != nil {
			return "", err
		}
		if err := s.checkMovePath(c.OriginalPath, rec.FromBucket); err != nil {
			return "", err
		}
		if err := checkIdentity(c.Destination, c.Identity); err != nil {
			return "", err
		}
		raw, rawTarget = c.Destination, c.OriginalPath
	}
	if err := os.MkdirAll(filepath.Dir(rec.OriginalPath), 0755); err != nil {
		return "", err
	}
	dest, _, err := s.movePair(rec.Destination, rec.OriginalPath, raw, rawTarget)
	if err != nil {
		return "", err
	}
	return filepath.Base(dest), nil
}

// CollectStats returns counts from the filesystem.
func (s *Store) CollectStats() (models.Stats, error) {
	return s.MediaStats(models.PhotoKind)
}

func (s *Store) MediaStats(kind models.MediaKind) (models.Stats, error) {
	var stats models.Stats
	for bucket, field := range map[models.Bucket]*int{
		models.BucketRoot: &stats.Root, models.BucketLiked: &stats.Liked,
		models.BucketShortlisted: &stats.Shortlisted, models.BucketDisliked: &stats.Disliked,
		models.BucketSharing: &stats.Sharing, models.BucketPosting: &stats.Posting, models.BucketPosted: &stats.Posted,
	} {
		dir, err := s.BucketDir(bucket)
		if err != nil {
			return models.Stats{}, err
		}
		n, err := scanner.CountMedia(dir, kind)
		if err != nil {
			return models.Stats{}, err
		}
		*field = n
		stats.Total += n
	}
	stats.Remaining = stats.Root
	// Physical disk usage includes both media kinds and sidecars.
	var err error
	stats.RootDirSizeBytes, err = scanner.BytesInTree(s.Root)
	return stats, err
}
