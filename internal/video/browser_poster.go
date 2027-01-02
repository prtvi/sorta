package video

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/jpeg"
	"os"
	"path/filepath"
)

var ErrInvalidPoster = errors.New("invalid browser thumbnail")

// StorePoster publishes a browser fallback under the same key as an FFmpeg
// poster. Keep browser details separate from trusted probe results.
func (m *Manager) StorePoster(s Source, data []byte, durationMS int64, width, height int) error {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || max(cfg.Width, cfg.Height) > 480 || durationMS <= 0 || min(width, height) < 1 || max(width, height) > 65535 {
		return ErrInvalidPoster
	}
	if _, err = jpeg.Decode(bytes.NewReader(data)); err != nil {
		return ErrInvalidPoster
	}
	var md Metadata
	md.Video.Width, md.Video.Height = width, height
	md.Video.DurationMS = &durationMS
	md.Video.SizeBytes = &s.Size
	info, err := json.Marshal(md)
	if err != nil {
		return err
	}

	m.moves.RLock()
	defer m.moves.RUnlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = m.prepare(); err != nil {
		return err
	}
	current, err := Inspect(s.Path)
	if err != nil || current.Revision != s.Revision {
		return os.ErrNotExist
	}
	k := key{s.Revision, Poster}
	dest := m.path(k)
	if ready(dest) || m.jobs[k] != nil {
		return nil
	}
	if err = publishFile(m.path(key{s.Revision, posterInfo}), info); err != nil {
		return err
	}
	if err = publishFile(dest, data); err != nil {
		return err
	}
	delete(m.failures, k)
	return nil
}

func publishFile(dest string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".work-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), dest)
}
