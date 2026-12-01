package main

import (
	"context"
	"errors"
	"time"
)

// Source is where cameras, recordings and frames come from.
// Two implementations: demoSource (fake data for trying the app anywhere)
// and blueIrisSource (the Blue Iris JSON API on the camera PC).
type Source interface {
	Mode() string
	Cameras(ctx context.Context) ([]Camera, error)
	// Coverage returns the time spans that have recorded video for a camera.
	Coverage(ctx context.Context, cam string, from, to time.Time) ([]Span, error)
	// Alerts returns motion/trigger events for all cameras.
	Alerts(ctx context.Context, from, to time.Time) ([]Alert, error)
	// Frame returns a JPEG of the recorded video at time t, scaled to roughly the given height.
	Frame(ctx context.Context, cam string, t time.Time, height int) ([]byte, error)
	// Oldest returns the time of the oldest recording that still exists.
	Oldest(ctx context.Context) (time.Time, error)
	// ClipNames returns the names of the original recordings covering a range (for the summary sheet).
	ClipNames(ctx context.Context, cam string, from, to time.Time) ([]string, error)
	// Export copies the range to a video file. destBase has no extension; the written path is returned.
	Export(ctx context.Context, cam string, from, to time.Time, destBase string) (string, error)
}

type Camera struct {
	ID      string `json:"id"`   // Blue Iris short name, never changed
	Name    string `json:"name"` // display name
	Enabled bool   `json:"enabled"`
}

type Span struct {
	Start int64 `json:"start"` // unix ms
	End   int64 `json:"end"`
}

type Alert struct {
	Camera string `json:"camera"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Memo   string `json:"memo,omitempty"`
}

var errNoVideo = errors.New("no recording at that time")

func ms(t time.Time) int64     { return t.UnixMilli() }
func fromMS(v int64) time.Time { return time.UnixMilli(v) }
func clampSpan(s Span, from, to int64) (Span, bool) {
	if s.End <= from || s.Start >= to {
		return s, false
	}
	if s.Start < from {
		s.Start = from
	}
	if s.End > to {
		s.End = to
	}
	return s, true
}
