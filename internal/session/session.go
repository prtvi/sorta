package session

import (
	"errors"

	"github.com/prtvi/sorta/internal/meta"
	"github.com/prtvi/sorta/internal/models"
)

// Path returns the unified meta.json path (session lives inside it).
func Path(root string) string {
	return meta.Path(root)
}

// Load reads session state from .sorta/meta.json.
// Corrupt meta without a usable backup yields empty state and nil error
// (same as missing) so the UI can still boot; Save will fail until fixed.
func Load(root string) (models.SessionState, error) {
	st, _, err := LoadKind(root, models.PhotoKind)
	return st, err
}

func LoadKind(root string, kind models.MediaKind) (models.SessionState, models.MediaKind, error) {
	f, err := meta.Read(root)
	if errors.Is(err, meta.ErrCorrupt) {
		return models.SessionState{}, models.PhotoKind, nil
	}
	if err != nil {
		return models.SessionState{}, "", err
	}
	if f.LastKind == "" {
		f.LastKind = models.PhotoKind
	}
	if kind == models.VideoKind {
		if f.VideoSession == nil {
			return models.SessionState{}, f.LastKind, nil
		}
		return *f.VideoSession, f.LastKind, nil
	}
	return f.Session, f.LastKind, nil
}

func Save(root string, st models.SessionState) error {
	return SaveKind(root, models.PhotoKind, st, false)
}

// Only explicit switches change the startup preference. Debounced position
// saves from either tab cannot switch the active kind.
func SaveKind(root string, kind models.MediaKind, st models.SessionState, activate bool) error {
	return meta.Update(root, func(f *meta.File) error {
		if kind == models.VideoKind {
			f.VideoSession = &st
		} else {
			f.Session = st
		}
		if activate {
			f.LastKind = kind
		}
		return nil
	})
}
