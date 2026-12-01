package main

import (
	"context"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// openPath opens a folder in Explorer/Finder or a URL in the default browser.
func openPath(p string) error {
	switch runtime.GOOS {
	case "windows":
		if len(p) > 4 && p[:4] == "http" {
			return exec.Command("rundll32", "url.dll,FileProtocolHandler", p).Start()
		}
		return exec.Command("explorer", p).Start()
	case "darwin":
		return exec.Command("open", p).Start()
	default:
		return exec.Command("xdg-open", p).Start()
	}
}

// ---- clock check against internet time (HTTPS Date headers) ----

type ClockStatus struct {
	Checked   bool    `json:"checked"`
	OffsetSec float64 `json:"offsetSec"` // PC clock minus internet time
	Source    string  `json:"source,omitempty"`
	Error     string  `json:"error,omitempty"`
	At        int64   `json:"at"`
}

var (
	clockMu   sync.Mutex
	lastClock ClockStatus
)

func checkClock(ctx context.Context) ClockStatus {
	clockMu.Lock()
	if lastClock.Checked && time.Since(time.UnixMilli(lastClock.At)) < 30*time.Minute {
		c := lastClock
		clockMu.Unlock()
		return c
	}
	clockMu.Unlock()

	st := ClockStatus{At: time.Now().UnixMilli()}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, u := range []string{"https://www.cloudflare.com/", "https://www.microsoft.com/"} {
		req, _ := http.NewRequestWithContext(ctx, "HEAD", u, nil)
		t0 := time.Now()
		res, err := client.Do(req)
		if err != nil {
			st.Error = "couldn't reach internet time"
			continue
		}
		res.Body.Close()
		rtt := time.Since(t0)
		srv, err := http.ParseTime(res.Header.Get("Date"))
		if err != nil {
			continue
		}
		// Date has 1-second resolution; assume it was stamped mid-request.
		local := t0.Add(rtt / 2)
		st.OffsetSec = local.Sub(srv.Add(500 * time.Millisecond)).Seconds()
		st.Checked, st.Source, st.Error = true, req.URL.Host, ""
		break
	}
	clockMu.Lock()
	lastClock = st
	clockMu.Unlock()
	return st
}
