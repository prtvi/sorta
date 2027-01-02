package video

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Source struct {
	Path     string
	Revision string
	Size     int64
	Modified time.Time
}

func Inspect(path string) (Source, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Source{}, err
	}
	if !fi.Mode().IsRegular() {
		return Source{}, os.ErrInvalid
	}
	return source(path, fi), nil
}

func source(path string, fi os.FileInfo) Source {
	digest := sha256.Sum256([]byte(fmt.Sprintf("v1:%s:%d:%d", identity(fi, path), fi.Size(), fi.ModTime().UnixNano())))
	return Source{path, fmt.Sprintf("%x", digest), fi.Size(), fi.ModTime()}
}

type Asset string

const (
	Probe      Asset = "metadata"
	Poster     Asset = "thumbnail"
	posterInfo Asset = "thumbnail-info"
	Proxy      Asset = "proxy"
)

var suffix = map[Asset]string{Probe: ".json", Poster: ".jpg", posterInfo: ".json", Proxy: ".mp4"}

func (m *Manager) path(k key) string {
	return filepath.Join(m.dir, string(k.asset), k.rev+suffix[k.asset])
}

// Never traverse user-supplied links under the shoot when writing or clearing cache.
func (m *Manager) prepare() error {
	dir := m.root
	for _, part := range []string{".sorta", "cache", "videos"} {
		dir = filepath.Join(dir, part)
		if err := ensureDir(dir); err != nil {
			return err
		}
	}
	for a := range suffix {
		if err := ensureDir(filepath.Join(m.dir, string(a))); err != nil {
			return err
		}
	}
	if !m.cleaned {
		m.cleaned = true
		for a := range suffix {
			dir := filepath.Join(m.dir, string(a))
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				if strings.HasPrefix(f.Name(), ".work-") && f.Type().IsRegular() {
					if info, err := f.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
						_ = os.Remove(filepath.Join(dir, f.Name()))
					}
				}
			}
		}
	}
	return nil
}

func ensureDir(dir string) error {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return os.Mkdir(dir, 0700)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("invalid cache directory")
	}
	return nil
}

func ready(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// PosterRevisions snapshots the disk cache once for a startup scan. No jobs
// are started, and a shoot without a cache doesn't need one just to scan.
func (m *Manager) PosterRevisions() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := os.Lstat(m.dir); err != nil || m.prepare() != nil {
		return nil
	}
	dir := filepath.Join(m.dir, string(Poster))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	revisions := make(map[string]bool, len(entries))
	for _, entry := range entries {
		rev, ok := strings.CutSuffix(entry.Name(), suffix[Poster])
		if ok && len(rev) == 64 && entry.Type().IsRegular() && ready(filepath.Join(dir, entry.Name())) {
			revisions[rev] = true
		}
	}
	return revisions
}

type Usage struct {
	Bytes       int64 `json:"bytes"`
	ProxyBytes  int64 `json:"proxyBytes"`
	ActiveBytes int64 `json:"activeBytes"`
	Budget      int64 `json:"budget"`
}

func (m *Manager) Cache(remove bool) (Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.prepare(); err != nil {
		return Usage{}, err
	}
	if remove {
		clear(m.failures)
	}
	return m.trim(remove, "")
}

// Only generated files with a revision key are eligible. Never delete an open stream.
func (m *Manager) trim(clear bool, keep string) (Usage, error) {
	u := Usage{Budget: m.budget}
	type item struct {
		path string
		info os.FileInfo
	}
	var candidates []item
	for a, ext := range suffix {
		if keep != "" && a != Proxy {
			continue
		}
		dir := filepath.Join(m.dir, string(a))
		entries, err := os.ReadDir(dir)
		if err != nil {
			return u, err
		}
		for _, e := range entries {
			rev, ok := strings.CutSuffix(e.Name(), ext)
			if !ok || len(rev) != 64 || strings.Trim(rev, "0123456789abcdef") != "" || !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if m.readers[path] > 0 || path == keep || m.jobs[key{rev, a}] != nil || (a == Probe && (m.jobs[key{rev, Poster}] != nil || m.jobs[key{rev, Proxy}] != nil)) {
				u.ActiveBytes += info.Size()
			} else if clear {
				if err := os.Remove(path); err != nil {
					return u, err
				}
				continue
			} else if a == Proxy {
				candidates = append(candidates, item{path, info})
			}
			u.Bytes += info.Size()
			if a == Proxy {
				u.ProxyBytes += info.Size()
			}
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].info.ModTime().Before(candidates[j].info.ModTime()) })
	for _, c := range candidates {
		if u.ProxyBytes <= m.budget {
			break
		}
		if err := os.Remove(c.path); err != nil {
			return u, err
		}
		u.ProxyBytes -= c.info.Size()
		u.Bytes -= c.info.Size()
	}
	return u, nil
}

func (m *Manager) Open(s Source, a Asset) (*os.File, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.prepare(); err != nil {
		return nil, nil, err
	}
	path := m.path(key{s.Revision, a})
	if !ready(path) {
		return nil, nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	m.readers[path]++
	if a == Proxy {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
	}
	return f, func() {
		f.Close()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.readers[path]--
		if m.readers[path] == 0 {
			delete(m.readers, path)
		}
	}, nil
}

func (s Source) Matches(fi os.FileInfo) bool { return s.Revision == source(s.Path, fi).Revision }
