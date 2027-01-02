package video

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const DefaultBudget int64 = 4 << 30
const (
	Current = iota
	Visible
	Next
	Background
)

type key struct {
	rev   string
	asset Asset
}
type job struct {
	source   Source
	priority int
	order    uint64
	running  bool
}
type Status struct {
	Revision string    `json:"revision"`
	State    string    `json:"state"`
	Error    string    `json:"error,omitempty"`
	Metadata *Metadata `json:"metadata,omitempty"`
}

type Manager struct {
	root, dir    string
	run          Runner
	budget       int64
	ctx          context.Context
	cancel       context.CancelFunc
	moves        sync.RWMutex
	mu           sync.Mutex
	wg           sync.WaitGroup
	jobs         map[key]*job
	failures     map[key]string
	readers      map[string]int
	serial       uint64
	small, large int
	cleaned      bool
	capabilities Capabilities
}

func New(root string, runner Runner, budget int64) *Manager {
	if runner == nil {
		runner = run
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		root: root, dir: filepath.Join(root, ".sorta", "cache", "videos"),
		run: runner, budget: budget, ctx: ctx, cancel: cancel,
		jobs: make(map[key]*job), failures: make(map[key]string), readers: make(map[string]int),
	}
}

func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	clear(m.jobs)
	m.mu.Unlock()
	m.wg.Wait()
}

func (m *Manager) metadata(rev string) *Metadata {
	return readMetadata(m.path(key{rev, Probe}))
}

func readMetadata(path string) *Metadata {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 2<<20 {
		return nil
	}
	data, err := os.ReadFile(path)
	var md Metadata
	if err != nil || json.Unmarshal(data, &md) != nil || md.Video.Width <= 0 || md.Video.Height <= 0 {
		return nil
	}
	return &md
}

// Request enqueues at most one job per revision and asset. Polling with
// start=false is observational and can never start a transcode.
func (m *Manager) Request(s Source, a Asset, priority int, start, retry bool) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Revision: s.Revision, State: "idle"}
	defer m.dispatch()
	if m.ctx.Err() != nil || m.prepare() != nil {
		st.State = "failed"
		st.Error = "Video cache unavailable"
		return st
	}
	k := key{s.Revision, a}
	st.Metadata = m.metadata(k.rev)
	if a == Probe && st.Metadata != nil || a != Probe && ready(m.path(k)) {
		st.State = "ready"
		// A browser still can supply display details, never FFmpeg stream indices.
		if a == Poster && st.Metadata == nil {
			st.Metadata = readMetadata(m.path(key{k.rev, posterInfo}))
			if start && m.capabilities.FFprobe != "" {
				id := key{k.rev, Probe}
				if m.jobs[id] == nil && m.failures[id] == "" && len(m.jobs) < 384 {
					m.serial++
					m.jobs[id] = &job{source: s, priority: priority, order: m.serial}
				}
			}
		}
		return st
	}
	for _, part := range []Asset{Probe, a} {
		if part == Probe && st.Metadata != nil {
			continue
		}
		id := key{k.rev, part}
		if retry && start {
			delete(m.failures, id)
		}
		if msg := m.failures[id]; msg != "" {
			st.State = "failed"
			st.Error = msg
			return st
		}
		j := m.jobs[id]
		if start && j == nil {
			if len(m.jobs) >= 512 || priority == Background && len(m.jobs) >= 384 {
				st.State = "busy"
				return st
			}
			m.serial++
			j = &job{source: s, priority: priority, order: m.serial}
			m.jobs[id] = j
		}
		if j != nil {
			if start && priority < j.priority {
				j.priority = priority
			}
			if part == a {
				st.State = "pending"
			}
		}
		if part == a {
			break
		}
	}
	return st
}

func (m *Manager) dispatch() {
	for m.ctx.Err() == nil {
		var best *job
		var id key
		for k, j := range m.jobs {
			if j.running || (k.asset == Proxy && m.large >= 1) || (k.asset != Proxy && m.small >= 2) {
				continue
			}
			if k.asset != Probe && m.jobs[key{k.rev, Probe}] != nil {
				continue
			}
			if best == nil || j.priority < best.priority || j.priority == best.priority && j.order < best.order {
				best = j
				id = k
			}
		}
		if best == nil {
			return
		}
		best.running = true
		if id.asset == Proxy {
			m.large++
		} else {
			m.small++
		}
		m.wg.Add(1)
		go m.execute(id, best, best.source)
	}
}

// BeginMove prevents publication between a filesystem rename and Moved.
// Encoding and existing range readers continue while the move runs.
func (m *Manager) BeginMove() func() {
	m.moves.Lock()
	return m.moves.Unlock
}

func (m *Manager) execute(k key, j *job, s Source) {
	defer m.wg.Done()
	dest := m.path(k)
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".work-*"+suffix[k.asset])
	var name string
	if err == nil {
		name = tmp.Name()
		tmp.Close()
		defer os.Remove(name)
		if cur, e := Inspect(s.Path); e != nil || cur.Revision != s.Revision {
			err = os.ErrNotExist
		} else {
			err = m.generate(s, k.asset, name)
		}
	}
	m.moves.RLock()
	defer m.moves.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if k.asset == Proxy {
		m.large--
	} else {
		m.small--
	}
	defer m.dispatch()
	if m.jobs[k] != j {
		return
	}
	if j.source.Path != s.Path && (err != nil || !ready(name)) {
		// A move raced the tool opening its input. Retry at the new location.
		j.running = false
		return
	}
	delete(m.jobs, k)
	cur, e := Inspect(j.source.Path)
	if e != nil || cur.Revision != k.rev {
		if k.asset == Probe {
			delete(m.jobs, key{k.rev, Poster})
			delete(m.jobs, key{k.rev, Proxy})
		}
		return
	}
	if err == nil && k.asset == Proxy {
		if fi, e := os.Stat(name); e == nil && fi.Size() > m.budget {
			err = errors.New("proxy exceeds cache budget")
		}
	}
	if err == nil && ready(name) {
		err = os.Rename(name, dest)
		if err == nil {
			if k.asset == Proxy {
				_, _ = m.trim(false, dest)
			}
			return
		}
	}
	msg := "Could not prepare " + string(k.asset) + ". Check the clip, FFmpeg installation and free space."
	if errors.Is(err, context.DeadlineExceeded) {
		msg = "Video preparation timed out"
	}
	if len(m.failures) >= 1024 {
		clear(m.failures)
	}
	m.failures[k] = msg
	if k.asset == Probe {
		delete(m.jobs, key{k.rev, Poster})
		delete(m.jobs, key{k.rev, Proxy})
	}
}

func (m *Manager) generate(s Source, a Asset, out string) error {
	timeout := 30 * time.Second
	if a == Proxy {
		timeout = 45 * time.Minute
	}
	ctx, cancel := context.WithTimeout(m.ctx, timeout)
	defer cancel()
	if a == Probe {
		md, err := m.probe(ctx, s)
		if err != nil {
			return err
		}
		data, err := json.Marshal(md)
		if err != nil {
			return err
		}
		return os.WriteFile(out, data, 0600)
	}
	md := m.metadata(s.Revision)
	if md == nil {
		return errors.New("metadata unavailable")
	}
	if a == Poster {
		return m.poster(ctx, s, *md, out)
	}
	return m.proxy(ctx, s, *md, out)
}

// Moved follows renames across buckets, including collision renames and undo.
func (m *Manager) Moved(old, next string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fi, err := os.Lstat(next)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	before, after := source(old, fi), source(next, fi)
	for a := range suffix {
		k, n := key{before.Revision, a}, key{after.Revision, a}
		if j := m.jobs[k]; j != nil {
			j.source = after
			if k != n {
				delete(m.jobs, k)
				m.jobs[n] = &job{source: after, priority: j.priority, order: j.order}
			}
		}
		if k != n && m.prepare() == nil && ready(m.path(k)) && !ready(m.path(n)) {
			_ = os.Rename(m.path(k), m.path(n))
		}
	}
	m.dispatch()
}

// Cached reads only existing metadata. Listing must not start tools or create a cache.
func (m *Manager) Cached(s Source) *Metadata {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := os.Lstat(m.dir); err != nil || m.prepare() != nil {
		return nil
	}
	return m.metadata(s.Revision)
}
