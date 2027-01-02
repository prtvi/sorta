// Package video prepares local playback assets independently of photo warmup.
package video

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

type Runner func(context.Context, string, ...string) ([]byte, error)

type limitedOutput struct{ buf bytes.Buffer }

func (w *limitedOutput) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > 2<<20 {
		return 0, errors.New("video tool output too large")
	}
	return w.buf.Write(p)
}

func run(ctx context.Context, tool string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	var stdout limitedOutput
	cmd.Stdout = &stdout
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.buf.Bytes(), nil
}

type Capabilities struct {
	FFmpeg   string `json:"ffmpeg"`
	FFprobe  string `json:"ffprobe"`
	Posters  bool   `json:"posters"`
	Proxy    bool   `json:"proxy"`
	AAC      bool   `json:"aac"`
	Guidance string `json:"guidance,omitempty"`
}

// Re-run on demand so installing tools does not require a new shoot.
func (m *Manager) Capabilities(ctx context.Context) Capabilities {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	version := func(tool string) string {
		b, err := m.run(ctx, tool, "-version")
		f := strings.Fields(string(b))
		if err != nil || len(f) < 3 || f[0] != tool || f[1] != "version" {
			return ""
		}
		return f[2]
	}
	c := Capabilities{FFmpeg: version("ffmpeg"), FFprobe: version("ffprobe")}
	if c.FFmpeg != "" && c.FFprobe != "" {
		data, _ := m.run(ctx, "ffmpeg", "-hide_banner", "-encoders")
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			switch f[1] {
			case "libx264":
				c.Proxy = true
			case "aac":
				c.AAC = true
			case "mjpeg":
				c.Posters = true
			}
		}
	}
	if !c.Posters || !c.Proxy || !c.AAC {
		c.Guidance = "Install FFmpeg and FFprobe on Sorta’s PATH with MJPEG, libx264 and AAC encoders, then recheck. Original playback is still available for browser-compatible clips."
	}
	// Only retry failures whose dependencies have become available.
	if ctx.Err() == nil {
		m.mu.Lock()
		prev := m.capabilities
		m.capabilities = c
		for k := range m.failures {
			if (prev.FFprobe == "" && c.FFprobe != "" && k.asset == Probe) ||
				(!prev.Posters && c.Posters && k.asset == Poster) ||
				(k.asset == Proxy && ((!prev.Proxy && c.Proxy) || (!prev.AAC && c.AAC))) {
				delete(m.failures, k)
			}
		}
		m.mu.Unlock()
	}
	return c
}

// No playlist, image sequence, network or nested protocol inputs.
var inputOptions = []string{"-v", "error", "-protocol_whitelist", "file", "-format_whitelist", "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,mxf"}
