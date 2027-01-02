package video

import (
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"strconv"
)

func dimensions(v Metadata, w, h int) (int, int) {
	x, y := float64(v.Video.Width), float64(v.Video.Height)
	if y > x {
		w, h = h, w
	}
	scale := math.Min(1, math.Min(float64(w)/x, float64(h)/y))
	return max(2, int(x*scale/2+1e-8)*2), max(2, int(y*scale/2+1e-8)*2)
}

func encodeArgs(s Source, md Metadata, seek float64, w, h int) []string {
	args := append([]string{"-nostdin", "-y", "-threads", "2"}, inputOptions...)
	if seek > 0 {
		args = append(args, "-ss", strconv.FormatFloat(seek, 'f', 3, 64))
	}
	// FFmpeg autorotates before filters. Do not rotate again.
	filter := fmt.Sprintf("scale=%d:%d,setsar=1", w, h)
	if md.HDR {
		filter += ",zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv"
	}
	return append(args, "-i", s.Path, "-map", fmt.Sprintf("0:%d", md.Stream), "-map_metadata", "-1", "-map_chapters", "-1", "-vf", filter, "-threads", "2")
}

func (m *Manager) proxy(ctx context.Context, s Source, md Metadata, out string) error {
	w, h := dimensions(md, 1280, 720)
	args := encodeArgs(s, md, 0, w, h)
	if md.HDR {
		args = append(args, "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709")
	}
	if md.Audio != nil {
		args = append(args, "-map", fmt.Sprintf("0:%d", *md.Audio), "-c:a", "aac", "-b:a", "128k", "-ac", "2")
	} else {
		args = append(args, "-an")
	}
	_, err := m.run(ctx, "ffmpeg", append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p", "-movflags", "+faststart", out)...)
	return err
}

func (m *Manager) poster(ctx context.Context, s Source, md Metadata, out string) error {
	w, h := dimensions(md, 480, 480)
	seeks := []float64{0}
	if d := md.Video.DurationMS; d != nil && *d > 0 {
		seconds := float64(*d) / 1000
		seeks = []float64{seconds * .1, seconds * .5, 0}
	}
	var fallback []byte
	for _, seek := range seeks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		args := encodeArgs(s, md, seek, w, h)
		if _, err := m.run(ctx, "ffmpeg", append(args, "-an", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "3", out)...); err != nil {
			continue
		}
		f, err := os.Open(out)
		if err != nil {
			continue
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			continue
		}
		b := img.Bounds()
		for y := 0; y < b.Dy(); y += 4 {
			for x := 0; x < b.Dx(); x += 4 {
				r, g, b, _ := img.At(x, y).RGBA()
				if max(r, g, b) > 4096 {
					return nil
				}
			}
		}
		fallback, _ = os.ReadFile(out)
	}
	if len(fallback) > 0 {
		return os.WriteFile(out, fallback, 0600)
	}
	return errors.New("no decodable frame")
}
