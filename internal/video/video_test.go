package video

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const fixture = `{"streams":[{"index":0,"codec_type":"video","width":800,"height":800,"disposition":{"attached_pic":1}},{"index":1,"codec_type":"video","width":1920,"height":1080,"avg_frame_rate":"30000/1001","side_data_list":[{"rotation":-90}],"codec_name":"hevc","color_transfer":"smpte2084"},{"index":2,"codec_type":"audio","channels":2,"codec_name":"aac"}],"format":{"duration":"1.234","tags":{"creation_time":"2025-01-01T01:01:01Z","com.apple.quicktime.model":"Phone"}}}`

func TestMetadata(t *testing.T) {
	md, err := parse([]byte(fixture), 100)
	v := md.Video
	if err != nil || v.Width != 1080 || v.Height != 1920 || v.FrameRate < 29.96 || v.FrameRate > 29.98 || *v.DurationMS != 1234 || *md.Audio != 2 || md.Camera != "Phone" || !md.HDR || md.Stream != 1 {
		t.Fatal(md, err)
	}
	if _, err := parse([]byte(`{"streams":[{"codec_type":"audio"}]}`), 0); err == nil {
		t.Fatal("accepted audio-only input")
	}
	md, err = parse([]byte(`{"streams":[{"codec_type":"video","width":301,"height":121,"avg_frame_rate":"0/0","r_frame_rate":"24/1"}],"format":{"duration":"N/A"}}`), 32)
	if err != nil || md.Video.DurationMS != nil || md.Audio != nil || md.Video.FrameRate != 24 {
		t.Fatal(md, err)
	}
}

func wait(t *testing.T, m *Manager, s Source, a Asset) Status {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		st := m.Request(s, a, Current, false, false)
		if st.State != "pending" {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not finish")
	return Status{}
}

func clip(t *testing.T, root, name string) Source {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte("clip"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDedupMoveClear(t *testing.T) {
	dir := t.TempDir()
	s := clip(t, dir, "example.mp4")
	var probes, encodes atomic.Int32
	m := New(dir, func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		if tool == "ffprobe" {
			probes.Add(1)
			return []byte(fixture), nil
		}
		encodes.Add(1)
		return nil, os.WriteFile(args[len(args)-1], []byte("proxy"), 0600)
	}, DefaultBudget)
	defer m.Close()
	for i := 0; i < 30; i++ {
		m.Request(s, Proxy, Current, true, false)
	}
	if st := wait(t, m, s, Proxy); st.State != "ready" {
		t.Fatal(st)
	}
	path := filepath.Join(dir, "moved.mov")
	if err := os.Rename(s.Path, path); err != nil {
		t.Fatal(err)
	}
	m.Moved(s.Path, path)
	next, _ := Inspect(path)
	if st := m.Request(next, Proxy, Current, true, false); st.State != "ready" || probes.Load() != 1 || encodes.Load() != 1 {
		t.Fatal(st)
	}
	_, release, err := m.Open(next, Proxy)
	if err != nil {
		t.Fatal(err)
	}
	if usage, err := m.Cache(true); err != nil || usage.ActiveBytes != 5 {
		t.Fatal(usage, err)
	}
	release()
	if u, err := m.Cache(true); err != nil || u.Bytes != 0 {
		t.Fatal(u, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestCancelAndMissingTools(t *testing.T) {
	dir := t.TempDir()
	s := clip(t, dir, "example.mp4")
	started := make(chan struct{})
	m := New(dir, func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		if args[0] == "-version" {
			return nil, exec.ErrNotFound
		}
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}, DefaultBudget)
	if m.Capabilities(t.Context()).Guidance == "" {
		t.Fatal("missing dependency guidance")
	}
	m.Request(s, Poster, Visible, true, false)
	<-started
	m.Close()
	if ready(m.path(key{s.Revision, Probe})) {
		t.Fatal("published after cancellation")
	}
}

func TestFailureAndRetry(t *testing.T) {
	dir := t.TempDir()
	s := clip(t, dir, "broken.mov")
	var n atomic.Int32
	m := New(dir, func(context.Context, string, ...string) ([]byte, error) {
		if n.Add(1) == 1 {
			return nil, errors.New("broken")
		}
		return []byte(fixture), nil
	}, DefaultBudget)
	defer m.Close()
	m.Request(s, Probe, Current, true, false)
	if wait(t, m, s, Probe).State != "failed" {
		t.Fatal("expected failure")
	}
	m.Request(s, Probe, Current, true, true)
	if wait(t, m, s, Probe).State != "ready" {
		t.Fatal("expected successful retry")
	}
}

func TestRealTools(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " unavailable")
		}
	}
	dir := t.TempDir()
	m := New(dir, nil, DefaultBudget)
	defer m.Close()
	c := m.Capabilities(t.Context())
	if !c.Proxy || !c.AAC || !c.Posters {
		t.Skipf("missing encoders: %+v", c)
	}
	path := filepath.Join(dir, "test clip.mov")
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=24", "-f", "lavfi", "-i", "sine=frequency=500", "-t", "2", "-c:v", "mpeg4", "-c:a", "aac", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	s, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []Asset{Poster, Proxy} {
		m.Request(s, a, Current, true, false)
		st := wait(t, m, s, a)
		if st.State != "ready" {
			t.Fatalf("%s: %+v", a, st)
		}
	}
	proxy, err := Inspect(m.path(key{s.Revision, Proxy}))
	if err != nil {
		t.Fatal(err)
	}
	md, err := m.probe(t.Context(), proxy)
	if err != nil || md.Video.VideoCodec != "h264" || md.Video.AudioCodec != "aac" || md.Video.Width != 1280 || md.Video.Height != 720 {
		t.Fatal(md, err)
	}
	t.Logf("2s source %d bytes, proxy %d bytes", s.Size, proxy.Size)
}

func TestMoveWhilePreparing(t *testing.T) {
	dir := t.TempDir()
	s := clip(t, dir, "before.mp4")
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m := New(dir, func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-finish:
				return nil, os.ErrNotExist
			}
		}
		return []byte(fixture), nil
	}, DefaultBudget)
	defer m.Close()
	m.Request(s, Probe, Visible, true, false)
	<-started
	next := filepath.Join(dir, "after.mp4")
	end := m.BeginMove()
	if err := os.Rename(s.Path, next); err != nil {
		end()
		t.Fatal(err)
	}
	close(finish)
	m.Moved(s.Path, next)
	end()
	cur, _ := Inspect(next)
	if st := wait(t, m, cur, Probe); st.State != "ready" || calls.Load() != 2 {
		t.Fatal(st)
	}
}

func TestReplacedSourceAndLRU(t *testing.T) {
	dir := t.TempDir()
	m := New(dir, func(ctx context.Context, tool string, args ...string) ([]byte, error) {
		if tool == "ffprobe" {
			return []byte(fixture), nil
		}
		return nil, os.WriteFile(args[len(args)-1], []byte("abc"), 0600)
	}, 6)
	defer m.Close()
	a, b, c := clip(t, dir, "a.mov"), clip(t, dir, "b.mov"), clip(t, dir, "c.mov")
	prepare := func(s Source) {
		m.Request(s, Proxy, Current, true, false)
		if st := wait(t, m, s, Proxy); st.State != "ready" {
			t.Fatal(st)
		}
	}
	prepare(a)
	prepare(b)
	_, release, err := m.Open(a, Proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	prepare(c)
	if ready(m.path(key{b.Revision, Proxy})) || !ready(m.path(key{a.Revision, Proxy})) {
		t.Fatal("wrong proxy evicted")
	}
	if err := os.WriteFile(a.Path, []byte("new content"), 0600); err != nil {
		t.Fatal(err)
	}
	next, _ := Inspect(a.Path)
	if st := m.Request(next, Proxy, Current, false, false); st.State != "idle" {
		t.Fatal("stale proxy reused")
	}
}

func TestRealPortrait(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " unavailable")
		}
	}
	dir := t.TempDir()
	m := New(dir, nil, DefaultBudget)
	defer m.Close()
	if !m.Capabilities(t.Context()).Proxy {
		t.Skip("missing encoder")
	}
	encode := func(args ...string) {
		if out, err := exec.CommandContext(t.Context(), "ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	flat, rotated := filepath.Join(dir, "flat.mov"), filepath.Join(dir, "portrait.mov")
	encode("-v", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=12", "-t", "0.25", "-c:v", "mpeg4", flat)
	encode("-v", "error", "-i", flat, "-c", "copy", "-metadata:s:v:0", "rotate=90", rotated)
	s, err := Inspect(rotated)
	if err != nil {
		t.Fatal(err)
	}
	m.Request(s, Proxy, Current, true, false)
	if st := wait(t, m, s, Proxy); st.State != "ready" {
		t.Fatal(st)
	}
	proxy, err := Inspect(m.path(key{s.Revision, Proxy}))
	if err != nil {
		t.Fatal(err)
	}
	md, err := m.probe(t.Context(), proxy)
	if err != nil || md.Video.Width != 360 || md.Video.Height != 640 || md.Audio != nil {
		t.Fatal(md, err)
	}
}

func TestRealHDR(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name + " unavailable")
		}
	}
	dir := t.TempDir()
	m := New(dir, nil, DefaultBudget)
	defer m.Close()
	if !m.Capabilities(t.Context()).Proxy {
		t.Skip("missing encoder")
	}
	filters, _ := exec.CommandContext(t.Context(), "ffmpeg", "-hide_banner", "-filters").Output()
	if !bytes.Contains(filters, []byte(" zscale ")) || !bytes.Contains(filters, []byte(" tonemap ")) {
		t.Skip("HDR filters unavailable")
	}
	path := filepath.Join(dir, "hdr.mp4")
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24", "-t", "1", "-c:v", "libx264", "-colorspace", "bt2020nc", "-color_primaries", "bt2020", "-color_trc", "smpte2084", path}
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	s, err := Inspect(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []Asset{Poster, Proxy} {
		m.Request(s, a, Current, true, false)
		if st := wait(t, m, s, a); st.State != "ready" || !st.Metadata.HDR {
			t.Fatalf("%s: %+v", a, st)
		}
	}
	data, err := exec.CommandContext(t.Context(), "ffprobe", "-v", "error", "-show_entries", "stream=color_transfer", m.path(key{s.Revision, Proxy})).Output()
	if err != nil || !bytes.Contains(data, []byte("bt709")) {
		t.Fatal(err, string(data))
	}
}

func TestDiskFullDuringProxy(t *testing.T) {
	root := t.TempDir()
	source := clip(t, root, "source.MOV")
	var attempts atomic.Int32
	m := New(root, func(_ context.Context, tool string, args ...string) ([]byte, error) {
		if tool == "ffprobe" {
			return []byte(fixture), nil
		}
		if err := os.WriteFile(args[len(args)-1], []byte("output"), 0600); err != nil {
			return nil, err
		}
		if attempts.Add(1) == 1 {
			return nil, syscall.ENOSPC
		}
		return nil, nil
	}, DefaultBudget)
	defer m.Close()
	m.Request(source, Proxy, Current, true, false)
	if st := wait(t, m, source, Proxy); st.State != "failed" {
		t.Fatal(st)
	}
	m.wg.Wait() // Failed status can be visible just before deferred temp-file cleanup.
	dest := m.path(key{source.Revision, Proxy})
	files, err := os.ReadDir(filepath.Dir(dest))
	if err != nil || len(files) != 0 {
		t.Fatalf("partial proxy left behind: %v %v", files, err)
	}
	m.Request(source, Proxy, Current, true, true)
	if st := wait(t, m, source, Proxy); st.State != "ready" {
		t.Fatal(st)
	}
	if data, err := os.ReadFile(source.Path); err != nil || string(data) != "clip" {
		t.Fatal("original changed", err)
	}
}

func TestProxyReuseAfterRestart(t *testing.T) {
	dir := t.TempDir()
	source := clip(t, dir, "unchanged.MP4")
	var runs atomic.Int32
	runner := func(_ context.Context, tool string, args ...string) ([]byte, error) {
		runs.Add(1)
		if tool == "ffprobe" {
			return []byte(fixture), nil
		}
		return nil, os.WriteFile(args[len(args)-1], []byte("complete"), 0600)
	}
	for i := 0; i < 2; i++ {
		m := New(dir, runner, DefaultBudget)
		m.Request(source, Proxy, Current, true, false)
		st := wait(t, m, source, Proxy)
		m.Close()
		if st.State != "ready" || runs.Load() != 2 {
			t.Fatalf("open %d: status %+v, tool calls %d", i, st, runs.Load())
		}
	}
}

func TestToolRecheckRestoresPoster(t *testing.T) {
	dir := t.TempDir()
	s := clip(t, dir, "missing.mov")
	var installed atomic.Bool
	m := New(dir, func(_ context.Context, tool string, args ...string) ([]byte, error) {
		if !installed.Load() {
			return nil, exec.ErrNotFound
		}
		if args[0] == "-version" {
			return []byte(tool + " version 1"), nil
		}
		if tool == "ffprobe" {
			return []byte(fixture), nil
		}
		if args[0] == "-hide_banner" && args[1] == "-encoders" {
			return []byte("V mjpeg\nV libx264\nA aac"), nil
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 4)), nil); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(args[len(args)-1], buf.Bytes(), 0600)
	}, DefaultBudget)
	defer m.Close()
	m.Capabilities(t.Context())
	m.Request(s, Poster, Visible, true, false)
	if st := wait(t, m, s, Poster); st.State != "failed" {
		t.Fatal(st)
	}
	installed.Store(true)
	if !m.Capabilities(t.Context()).Posters {
		t.Fatal("missing poster support")
	}
	m.Request(s, Poster, Visible, true, false)
	if st := wait(t, m, s, Poster); st.State != "ready" {
		t.Fatal(st)
	}
}
