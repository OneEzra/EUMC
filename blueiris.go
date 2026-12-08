package main

// Blue Iris JSON API client.
//
// IMPORTANT: written from the public Blue Iris documentation (Help > Web server > JSON interface)
// and has NOT yet been tested against the real camera PC. Field names marked "verify" must be
// checked against sample responses captured on site before relying on this.

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type blueIrisSource struct {
	base, user, pass string
	client           *http.Client

	mu       sync.Mutex
	session  string
	oldest   time.Time
	oldestAt time.Time
}

func newBlueIrisSource(base, user, pass string) *blueIrisSource {
	return &blueIrisSource{
		base:   strings.TrimRight(base, "/"),
		user:   user,
		pass:   pass,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (b *blueIrisSource) Mode() string { return "blueiris" }

type biResp struct {
	Result  string          `json:"result"`
	Session string          `json:"session"`
	Data    json.RawMessage `json:"data"`
}

func (b *blueIrisSource) post(ctx context.Context, body map[string]any) (*biResp, error) {
	buf, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", b.base+"/json", bytes.NewReader(buf))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := b.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("can't reach Blue Iris at %s: %w", b.base, err)
	}
	defer res.Body.Close()
	var r biResp
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("unexpected reply from Blue Iris: %w", err)
	}
	return &r, nil
}

func (b *blueIrisSource) login(ctx context.Context) error {
	r, err := b.post(ctx, map[string]any{"cmd": "login"})
	if err != nil {
		return err
	}
	sum := md5.Sum([]byte(b.user + ":" + r.Session + ":" + b.pass))
	r2, err := b.post(ctx, map[string]any{"cmd": "login", "session": r.Session, "response": hex.EncodeToString(sum[:])})
	if err != nil {
		return err
	}
	if r2.Result != "success" {
		return errors.New("Blue Iris rejected the login. Check the user name and password in Settings")
	}
	b.session = r.Session
	return nil
}

// call runs a command, logging in first if needed and retrying once on an expired session.
func (b *blueIrisSource) call(ctx context.Context, body map[string]any, out any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for attempt := 0; attempt < 2; attempt++ {
		if b.session == "" {
			if err := b.login(ctx); err != nil {
				return err
			}
		}
		body["session"] = b.session
		r, err := b.post(ctx, body)
		if err != nil {
			return err
		}
		if r.Result != "success" {
			b.session = ""
			continue
		}
		if out != nil && len(r.Data) > 0 {
			return json.Unmarshal(r.Data, out)
		}
		return nil
	}
	return fmt.Errorf("Blue Iris command %v failed", body["cmd"])
}

func (b *blueIrisSource) sessionID(ctx context.Context) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.session == "" {
		if err := b.login(ctx); err != nil {
			return "", err
		}
	}
	return b.session, nil
}

func (b *blueIrisSource) Cameras(ctx context.Context) ([]Camera, error) {
	var list []map[string]any
	if err := b.call(ctx, map[string]any{"cmd": "camlist"}, &list); err != nil {
		return nil, err
	}
	var out []Camera
	for _, c := range list {
		id, _ := c["optionValue"].(string)
		if id == "" || strings.HasPrefix(id, "@") || strings.EqualFold(id, "index") {
			continue
		}
		if _, isGroup := c["group"]; isGroup { // verify: groups carry a "group" member list
			continue
		}
		name, _ := c["optionDisplay"].(string)
		enabled, _ := c["isEnabled"].(bool)
		out = append(out, Camera{ID: id, Name: name, Enabled: enabled})
	}
	return out, nil
}

type biClip struct {
	Camera string  `json:"camera"`
	Path   string  `json:"path"` // verify: e.g. "@123456.bvr"
	Date   float64 `json:"date"` // verify: clip start, unix seconds
	Msec   float64 `json:"msec"` // verify: clip length in ms
	Offset float64 `json:"offset"`
}

func (c biClip) span() Span {
	s := int64(c.Date * 1000)
	return Span{s, s + int64(c.Msec)}
}

func (b *blueIrisSource) clips(ctx context.Context, cam string, from, to time.Time) ([]biClip, error) {
	var list []biClip
	err := b.call(ctx, map[string]any{
		"cmd": "cliplist", "camera": cam, "startdate": from.Unix(), "enddate": to.Unix(), "tiles": false,
	}, &list)
	// Blue Iris also lists its own exports (MP4s in its Clipboard folder) as clips of the camera.
	// Only the .bvr recordings are real footage; exporting from an export fails.
	recordings := list[:0]
	for _, c := range list {
		if strings.HasSuffix(strings.ToLower(c.Path), ".bvr") {
			recordings = append(recordings, c)
		}
	}
	list = recordings
	sort.Slice(list, func(i, j int) bool { return list[i].Date < list[j].Date })
	return list, err
}

func (b *blueIrisSource) Coverage(ctx context.Context, cam string, from, to time.Time) ([]Span, error) {
	// Ask a little before "from" so a clip that started earlier is included.
	list, err := b.clips(ctx, cam, from.Add(-3*time.Hour), to)
	if err != nil {
		return nil, err
	}
	var out []Span
	for _, c := range list {
		s, ok := clampSpan(c.span(), ms(from), ms(to))
		if !ok {
			continue
		}
		if n := len(out); n > 0 && s.Start <= out[n-1].End+2000 {
			out[n-1].End = max(out[n-1].End, s.End)
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (b *blueIrisSource) Alerts(ctx context.Context, from, to time.Time) ([]Alert, error) {
	var list []biClip // verify: alertlist items share camera/path/date/msec fields
	if err := b.call(ctx, map[string]any{"cmd": "alertlist", "camera": "index", "startdate": from.Unix()}, &list); err != nil {
		return nil, err
	}
	var out []Alert
	for _, a := range list {
		s := int64(a.Date * 1000)
		if s >= ms(to) {
			continue
		}
		d := int64(a.Msec)
		if d < 10000 {
			d = 10000
		}
		out = append(out, Alert{Camera: a.Camera, Start: s, End: s + d, Memo: "Alert"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

func (b *blueIrisSource) Oldest(ctx context.Context) (time.Time, error) {
	b.mu.Lock()
	if time.Since(b.oldestAt) < 30*time.Minute {
		t := b.oldest
		b.mu.Unlock()
		return t, nil
	}
	b.mu.Unlock()
	list, err := b.clips(ctx, "index", time.Unix(0, 0), time.Now())
	if err != nil || len(list) == 0 {
		return time.Time{}, err
	}
	t := time.UnixMilli(list[0].span().Start)
	b.mu.Lock()
	b.oldest, b.oldestAt = t, time.Now()
	b.mu.Unlock()
	return t, nil
}

func (b *blueIrisSource) clipAt(ctx context.Context, cam string, t time.Time) (biClip, error) {
	list, err := b.clips(ctx, cam, t.Add(-3*time.Hour), t.Add(time.Minute))
	if err != nil {
		return biClip{}, err
	}
	for _, c := range list {
		s := c.span()
		if ms(t) >= s.Start && ms(t) < s.End {
			return c, nil
		}
	}
	return biClip{}, errNoVideo
}

func (b *blueIrisSource) Frame(ctx context.Context, cam string, t time.Time, height int) ([]byte, error) {
	c, err := b.clipAt(ctx, cam, t)
	if err != nil {
		return nil, err
	}
	sid, err := b.sessionID(ctx)
	if err != nil {
		return nil, err
	}
	off := ms(t) - c.span().Start
	// verify: UI3 requests recorded frames like /file/clips/<path>?time=<ms offset>&h=<height>
	u := fmt.Sprintf("%s/file/clips/%s?time=%d&cache=1&h=%d&session=%s",
		b.base, url.PathEscape(strings.TrimPrefix(c.Path, "/")), off, height, url.QueryEscape(sid))
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	res, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("Blue Iris returned %s for a frame", res.Status)
	}
	return io.ReadAll(res.Body)
}

func (b *blueIrisSource) ClipNames(ctx context.Context, cam string, from, to time.Time) ([]string, error) {
	list, err := b.clips(ctx, cam, from.Add(-3*time.Hour), to)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range list {
		if _, ok := clampSpan(c.span(), ms(from), ms(to)); ok {
			out = append(out, c.Path)
		}
	}
	return out, nil
}

// Export asks Blue Iris to convert the range to MP4 (no re-encode), waits, then downloads it.
// verify: the "export" command parameters and the way finished exports are listed and downloaded.
// Until that is confirmed on the camera PC, every reply is written to app.log.
func (b *blueIrisSource) Export(ctx context.Context, cam string, from, to time.Time, destBase string) (string, error) {
	list, err := b.clips(ctx, cam, from.Add(-3*time.Hour), to)
	if err != nil {
		return "", err
	}
	var parts []biClip
	for _, c := range list {
		if _, ok := clampSpan(c.span(), ms(from), ms(to)); ok {
			parts = append(parts, c)
		}
	}
	if len(parts) == 0 {
		return "", errNoVideo
	}
	var written []string
	for i, c := range parts {
		s, _ := clampSpan(c.span(), ms(from), ms(to))
		dest := destBase + ".mp4"
		if len(parts) > 1 {
			dest = fmt.Sprintf("%s part %d.mp4", destBase, i+1)
		}
		// What is already in Blue Iris's export list, so the new entry can be told apart.
		before, _ := b.exportList(ctx)
		seen := map[string]bool{}
		for _, e := range before {
			seen[exportKey(e)] = true
		}
		var started json.RawMessage
		if err := b.call(ctx, map[string]any{
			"cmd": "export", "path": c.Path,
			"startms": s.Start - c.span().Start, "msec": s.End - s.Start,
			"format": 1, "reencode": false, "audio": true,
		}, &started); err != nil {
			log.Printf("blue iris: export of %s failed to start: %v", c.Path, err)
			return "", err
		}
		log.Printf("blue iris: export of %s queued (%d ms from %d), reply: %s", c.Path, s.End-s.Start, s.Start-c.span().Start, short(started))
		var startedObj map[string]any
		_ = json.Unmarshal(started, &startedObj)
		uri, err := b.waitExport(ctx, c.Path, seen, startedObj, time.Duration(s.End-s.Start)*time.Millisecond)
		if err != nil {
			log.Printf("blue iris: export of %s: %v", c.Path, err)
			return "", err
		}
		if err := b.download(ctx, uri, dest); err != nil {
			log.Printf("blue iris: download of %s failed: %v", uri, err)
			return "", err
		}
		log.Printf("blue iris: saved %s", dest)
		written = append(written, dest)
	}
	return strings.Join(written, "\n"), nil
}

// exportList is Blue Iris's list of queued and finished exports.
func (b *blueIrisSource) exportList(ctx context.Context) ([]map[string]any, error) {
	var raw json.RawMessage
	if err := b.call(ctx, map[string]any{"cmd": "export"}, &raw); err != nil {
		return nil, err
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("unexpected export list from Blue Iris: %s", short(raw))
	}
	return list, nil
}

func exportKey(e map[string]any) string {
	return fmt.Sprint(e["uri"], "|", e["path"], "|", e["created"], "|", e["id"])
}

func str(e map[string]any, k string) string { s, _ := e[k].(string); return s }

// short trims a Blue Iris reply for the log.
func short(b []byte) string {
	if len(b) > 1500 {
		return string(b[:1500]) + "…"
	}
	return string(b)
}

// exportPct reads an entry's progress (0–100) if Blue Iris gives one.
func exportPct(e map[string]any) (float64, bool) {
	for _, k := range []string{"progress", "pct", "percent"} {
		if p, ok := e[k].(float64); ok && p >= 0 && p <= 100 {
			if p > 0 && p < 1 && p != float64(int(p)) {
				p *= 100 // a 0–1 fraction
			}
			return p, true
		}
	}
	return 0, false
}

// waitExport polls Blue Iris until our export is finished and returns its download path.
// Our entry is the one Blue Iris named when it queued the export, or else the one that wasn't
// in the list before (exports run one at a time), or else one made from the same clip.
func (b *blueIrisSource) waitExport(ctx context.Context, clipPath string, seen map[string]bool, started map[string]any, length time.Duration) (string, error) {
	// No fixed time limit: a long clip can take as long as it needs while Blue Iris shows it
	// moving (progress, status or size changing). We only give up if our export never appears,
	// or stops changing for stallLimit. The whole export has a 12-hour backstop.
	const appearLimit, stallLimit = 3 * time.Minute, 5 * time.Minute
	lastChange, lastSig, found := time.Now(), "", false
	_ = length
	ids := map[string]bool{}
	for _, k := range []string{"path", "uri", "id"} {
		if v := fmt.Sprint(started[k]); started[k] != nil && v != "" && v != clipPath {
			ids[v] = true
		}
	}
	ours := func(e map[string]any) bool {
		for _, k := range []string{"path", "uri", "id"} {
			if e[k] != nil && ids[fmt.Sprint(e[k])] {
				return true
			}
		}
		if len(ids) > 0 {
			return false
		}
		if !seen[exportKey(e)] {
			return true
		}
		src := str(e, "path")
		return src != "" && strings.Contains(src, strings.Trim(clipPath, "@/"))
	}
	// Blue Iris drops a finished export from its list instead of marking it done, so an export
	// that was listed and then disappears has finished. The queue reply already names the file.
	startedURI := str(started, "uri")
	startedAt := time.Now()
	lastLogged := ""
	for {
		var raw json.RawMessage
		if err := b.call(ctx, map[string]any{"cmd": "export"}, &raw); err != nil {
			return "", err
		}
		if r := string(raw); r != lastLogged { // log each change, so the format can be checked later
			log.Printf("blue iris: export list: %s", short(raw))
			lastLogged = r
		}
		var list []map[string]any
		if err := json.Unmarshal(raw, &list); err != nil {
			return "", fmt.Errorf("unexpected export list from Blue Iris: %s", short(raw))
		}
		present := false
		for _, e := range list {
			if !ours(e) {
				continue
			}
			present = true
			status := strings.ToLower(str(e, "status"))
			uri := str(e, "uri")
			if uri != "" {
				startedURI = uri
			}
			p, hasPct := exportPct(e)
			if sig := fmt.Sprint(status, "|", e["progress"], "|", e["pct"], "|", e["percent"], "|", e["size"], "|", uri); !found || sig != lastSig {
				found, lastSig, lastChange = true, sig, time.Now()
			}
			if hasPct {
				reportProgress(ctx, p*0.7)
			}
			switch {
			case strings.Contains(status, "error") || strings.Contains(status, "fail"):
				msg := str(e, "error")
				if msg == "" {
					msg = status
				}
				return "", fmt.Errorf("Blue Iris reported an export error: %s", msg)
			case uri != "" && (status == "done" || status == "complete" || status == "completed" || status == "finished" ||
				(status == "" && hasPct && p >= 100)):
				return uri, nil
			}
		}
		// Gone from the list after being seen, or never listed at all once Blue Iris has had
		// time to finish a short clip: treat it as finished. If it actually failed, the
		// download of startedURI fails and reports that instead.
		if !present && startedURI != "" && (found || time.Since(startedAt) > 15*time.Second) {
			log.Printf("blue iris: export left the list; treating it as finished: %s", startedURI)
			return startedURI, nil
		}
		idle := time.Since(lastChange)
		if !found && idle > appearLimit {
			return "", fmt.Errorf("Blue Iris didn't start the export within %s (the replies are in app.log)", appearLimit)
		}
		if found && idle > stallLimit {
			return "", fmt.Errorf("Blue Iris's export stopped moving for %s (the replies are in app.log)", stallLimit)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (b *blueIrisSource) download(ctx context.Context, uri, dest string) error {
	sid, err := b.sessionID(ctx)
	if err != nil {
		return err
	}
	// Blue Iris names exports with a Windows path ("Clipboard\Cam2....mp4"); turn it into a URL path.
	parts := strings.Split(strings.Trim(strings.ReplaceAll(uri, `\`, "/"), "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	u := fmt.Sprintf("%s/clips/%s?session=%s", b.base, strings.Join(parts, "/"), url.QueryEscape(sid))
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	res, err := (&http.Client{Timeout: 30 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	log.Printf("blue iris: download /clips/%s: %s, %d bytes", strings.TrimPrefix(uri, "/"), res.Status, res.ContentLength)
	if res.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", res.Status)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	body := io.Reader(res.Body)
	if res.ContentLength > 0 {
		body = &progressReader{r: res.Body, ctx: ctx, size: res.ContentLength, from: 70, to: 100}
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
