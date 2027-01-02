package video

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/prtvi/sorta/internal/models"
)

type Metadata struct {
	Video   models.VideoDetails `json:"video"`
	Camera  string              `json:"camera,omitempty"`
	TakenAt string              `json:"taken_at,omitempty"`
	Stream  int                 `json:"stream"`
	Audio   *int                `json:"audio,omitempty"`
	HDR     bool                `json:"hdr,omitempty"`
}

type stream struct {
	Index, Width, Height, Channels int
	Type                           string `json:"codec_type"`
	Codec                          string `json:"codec_name"`
	Transfer                       string `json:"color_transfer"`
	Avg                            string `json:"avg_frame_rate"`
	Rate                           string `json:"r_frame_rate"`
	Duration                       string
	Tags                           map[string]string
	Disposition                    struct {
		Cover   int `json:"attached_pic"`
		Default int
	}
	Side []struct{ Rotation *int } `json:"side_data_list"`
}

func rate(s string) float64 {
	a, b, ok := strings.Cut(s, "/")
	n, _ := strconv.ParseFloat(a, 64)
	if ok {
		d, _ := strconv.ParseFloat(b, 64)
		if d <= 0 {
			return 0
		}
		n /= d
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 0
	}
	return n
}

func parse(data []byte, size int64) (Metadata, error) {
	var doc struct {
		Streams []stream
		Format  struct {
			Duration string
			BitRate  string `json:"bit_rate"`
			Tags     map[string]string
		}
	}
	var m Metadata
	if err := json.Unmarshal(data, &doc); err != nil {
		return m, err
	}
	var main *stream
	for i := range doc.Streams {
		s := &doc.Streams[i]
		if s.Type == "audio" && m.Audio == nil {
			m.Audio = &s.Index
			m.Video.AudioCodec = s.Codec
			m.Video.AudioChannels = s.Channels
		}
		if s.Type != "video" || s.Disposition.Cover != 0 || s.Width <= 0 || s.Height <= 0 {
			continue
		}
		if main == nil || s.Disposition.Default > main.Disposition.Default || (s.Disposition.Default == main.Disposition.Default && s.Width*s.Height > main.Width*main.Height) {
			main = s
		}
	}
	if main == nil {
		return m, errors.New("no video stream")
	}
	v := &m.Video
	m.Stream = main.Index
	m.HDR = main.Transfer == "smpte2084" || main.Transfer == "arib-std-b67"
	v.SizeBytes = &size
	v.Width, v.Height = main.Width, main.Height
	v.VideoCodec = main.Codec
	v.Bitrate, _ = strconv.ParseInt(doc.Format.BitRate, 10, 64)
	v.FrameRate = rate(main.Avg)
	if v.FrameRate == 0 {
		v.FrameRate = rate(main.Rate)
	}
	for _, s := range []string{doc.Format.Duration, main.Duration} {
		if seconds := rate(s); seconds > 0 && seconds < 1e12 {
			ms := int64(math.Round(seconds * 1000))
			v.DurationMS = &ms
			break
		}
	}
	tag := func(keys ...string) string {
		for _, key := range keys {
			for _, tags := range []map[string]string{doc.Format.Tags, main.Tags} {
				if val := strings.TrimSpace(tags[key]); val != "" {
					return val
				}
			}
		}
		return ""
	}
	if n, err := strconv.Atoi(tag("rotate")); err == nil {
		v.Rotation = &n
	}
	for _, d := range main.Side {
		if d.Rotation != nil {
			v.Rotation = d.Rotation
			break
		}
	}
	if v.Rotation != nil && *v.Rotation%180 != 0 && *v.Rotation%90 == 0 {
		v.Width, v.Height = v.Height, v.Width
	}
	m.Camera = strings.TrimSpace(tag("com.apple.quicktime.make", "make") + " " + tag("com.apple.quicktime.model", "model"))
	if t, err := time.Parse(time.RFC3339, tag("creation_time", "com.apple.quicktime.creationdate")); err == nil {
		m.TakenAt = t.Format("2006-01-02 15:04:05")
	}
	return m, nil
}

func (m *Manager) probe(ctx context.Context, s Source) (Metadata, error) {
	args := append([]string{}, inputOptions...)
	data, err := m.run(ctx, "ffprobe", append(args, "-show_streams", "-show_format", "-of", "json", "-i", s.Path)...)
	if err != nil {
		return Metadata{}, err
	}
	return parse(data, s.Size)
}
