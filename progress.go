package main

import (
	"context"
	"io"
	"sync"
	"time"
)

// Export progress. An export runs in the background; the page polls for its state.
// Each item is one step the person can see: the summary page, one moment on one camera,
// or the copy to another drive.

type jobItem struct {
	Key      string  `json:"key"`      // "summary", "copy", or "<momentID>/<camera>"
	Moment   string  `json:"moment"`   // moment ID for video items
	Camera   string  `json:"camera"`   // camera ID for video items
	State    string  `json:"state"`    // waiting, working, done, failed
	Pct      float64 `json:"pct"`      // 0–100 when known, -1 when the source can't tell
	VideoSec float64 `json:"videoSec"` // length of footage, used for time estimates
	Started  int64   `json:"started,omitempty"`
	Ended    int64   `json:"ended,omitempty"`
	Error    string  `json:"error,omitempty"`
}

type exportJob struct {
	mu sync.Mutex
	jobView
}

// jobView is what the page sees of an export.
type jobView struct {
	Incident string        `json:"incident"`
	Items    []*jobItem    `json:"items"`
	Started  int64         `json:"started"`
	Done     bool          `json:"done"`
	Error    string        `json:"error,omitempty"`
	Result   *exportResult `json:"result,omitempty"`
}

func (j *exportJob) item(key string) *jobItem {
	for _, it := range j.Items {
		if it.Key == key {
			return it
		}
	}
	return nil
}

// set updates one item under the lock.
func (j *exportJob) set(key string, f func(*jobItem)) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if it := j.item(key); it != nil {
		f(it)
	}
}

func (j *exportJob) start(key string) {
	j.set(key, func(it *jobItem) { it.State, it.Started = "working", time.Now().UnixMilli() })
}

func (j *exportJob) finish(key string, err error) {
	j.set(key, func(it *jobItem) {
		it.Ended = time.Now().UnixMilli()
		if err != nil {
			it.State, it.Error = "failed", err.Error()
			return
		}
		it.State, it.Pct = "done", 100
	})
}

// snapshot is a copy safe to send to the page.
func (j *exportJob) snapshot() jobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := j.jobView
	out.Items = nil
	for _, it := range j.Items {
		c := *it
		out.Items = append(out.Items, &c)
	}
	return out
}

// Sources report progress for the current export step through the context.
type progressKey struct{}

func withProgress(ctx context.Context, f func(pct float64)) context.Context {
	return context.WithValue(ctx, progressKey{}, f)
}

func reportProgress(ctx context.Context, pct float64) {
	if f, ok := ctx.Value(progressKey{}).(func(float64)); ok {
		f(min(max(pct, 0), 100))
	}
}

// progressReader reports how much of a download has arrived (from..to percent of the step).
type progressReader struct {
	r          io.Reader
	ctx        context.Context
	read, size int64
	from, to   float64
	last       time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.size > 0 && time.Since(p.last) > 250*time.Millisecond {
		p.last = time.Now()
		reportProgress(p.ctx, p.from+(p.to-p.from)*float64(p.read)/float64(p.size))
	}
	return n, err
}
