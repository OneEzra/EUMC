package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Destination struct {
	Path  string `json:"path"`
	Label string `json:"label"`
	Free  uint64 `json:"free"`
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v)
}

// guard blocks requests from other websites: the Host must be loopback (stops DNS rebinding)
// and state-changing requests must carry a custom header (forces a CORS preflight we never allow).
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-VSL") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) routes(static http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", static)
	mux.HandleFunc("GET /api/status", a.hStatus)
	mux.HandleFunc("GET /api/cameras", a.hCameras)
	mux.HandleFunc("GET /api/frame", a.hFrame)
	mux.HandleFunc("GET /api/alerts", a.hAlerts)
	mux.HandleFunc("GET /api/names", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.store.RecentNames()) })
	mux.HandleFunc("GET /api/destinations", func(w http.ResponseWriter, r *http.Request) {
		d := destinations()
		if d == nil {
			d = []Destination{}
		}
		writeJSON(w, d)
	})
	mux.HandleFunc("GET /api/incidents", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.store.List()) })
	mux.HandleFunc("POST /api/incidents", a.hCreate)
	mux.HandleFunc("GET /api/incidents/{id}", a.hGet)
	mux.HandleFunc("POST /api/incidents/{id}/reopen", a.hReopen)
	mux.HandleFunc("POST /api/incidents/{id}/search", a.hSearch)
	mux.HandleFunc("POST /api/incidents/{id}/moments", a.hAddMoment)
	mux.HandleFunc("DELETE /api/incidents/{id}/moments/{mid}", a.hDelMoment)
	mux.HandleFunc("POST /api/incidents/{id}/notes", a.hAddNote)
	mux.HandleFunc("DELETE /api/incidents/{id}/notes/{nid}", a.hDelNote)
	mux.HandleFunc("POST /api/incidents/{id}/export", a.hExport)
	mux.HandleFunc("GET /api/incidents/{id}/export", a.hExportProgress)
	mux.HandleFunc("GET /api/exports", a.hExports)
	mux.HandleFunc("GET /api/update", a.hUpdate)
	mux.HandleFunc("POST /api/update/install", a.hUpdateInstall)
	mux.HandleFunc("POST /api/incidents/{id}/keep", a.hKeep)
	mux.HandleFunc("POST /api/incidents/{id}/still-needed", a.hStillNeeded)
	mux.HandleFunc("POST /api/incidents/{id}/open", a.hOpen)
	mux.HandleFunc("POST /api/open-exports", func(w http.ResponseWriter, r *http.Request) {
		_ = os.MkdirAll(a.settings().ExportRoot, 0o755)
		if err := openPath(a.settings().ExportRoot); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/open-log", func(w http.ResponseWriter, r *http.Request) {
		if err := openPath(configDir()); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/settings", a.hGetSettings)
	mux.HandleFunc("POST /api/settings", a.hSaveSettings)
	mux.HandleFunc("POST /api/settings/test", a.hTestSettings)
	mux.HandleFunc("POST /api/cleanup/install", func(w http.ResponseWriter, r *http.Request) {
		out, err := installCleanupTask()
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		a.store.Log("cleanup_task_installed", nil, out)
		writeJSON(w, map[string]string{"result": out})
	})
	mux.HandleFunc("POST /api/cleanup/run", func(w http.ResponseWriter, r *http.Request) {
		n, err := a.runCleanup(r.Context())
		res := map[string]any{"cleaned": n}
		if err != nil {
			res["error"] = err.Error()
		}
		writeJSON(w, res)
	})
	return guard(mux)
}

func (a *App) hStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	s := a.settings()
	res := map[string]any{
		"version": version, "mode": a.source.Mode(), "os": runtime.GOOS,
		"exportRoot": s.ExportRoot, "retentionDays": s.RetentionDays,
		"padBeforeSec": s.PadBeforeSec, "padAfterSec": s.PadAfterSec,
		"cleanupTask": cleanupTaskInstalled(),
	}
	clockMu.Lock()
	res["clock"] = lastClock
	clockMu.Unlock()
	go checkClock(context.Background())
	if free, err := diskFree(s.ExportRoot); err == nil {
		res["free"] = free
	}
	if t, err := a.source.Oldest(ctx); err == nil && !t.IsZero() {
		res["oldest"] = t.UnixMilli()
	} else if err != nil {
		res["sourceError"] = err.Error()
	}
	now := time.Now()
	var review, soon []map[string]any
	for _, in := range a.store.List() {
		if in.Keep && in.KeepReviewAt > 0 && now.UnixMilli() > in.KeepReviewAt {
			review = append(review, map[string]any{"id": in.ID, "reason": in.Reason, "name": in.Name})
		}
		if !in.Keep && !in.VideoRemoved && in.DeleteAfter > 0 && in.DeleteAfter < now.Add(14*24*time.Hour).UnixMilli() {
			soon = append(soon, map[string]any{"id": in.ID, "reason": in.Reason, "deleteAfter": in.DeleteAfter})
		}
	}
	res["reviewDue"], res["deletingSoon"] = review, soon
	writeJSON(w, res)
}

func (a *App) hCameras(w http.ResponseWriter, r *http.Request) {
	cams, err := a.source.Cameras(r.Context())
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	writeJSON(w, cams)
}

func qInt(r *http.Request, k string) int64 {
	v, _ := strconv.ParseInt(r.URL.Query().Get(k), 10, 64)
	return v
}

func (a *App) hFrame(w http.ResponseWriter, r *http.Request) {
	cam := r.URL.Query().Get("cam")
	t := qInt(r, "t")
	h := int(qInt(r, "h"))
	img, err := a.source.Frame(r.Context(), cam, time.UnixMilli(t), h)
	if err != nil {
		if errors.Is(err, errNoVideo) {
			http.Error(w, "no recording", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(img)
}

func (a *App) hAlerts(w http.ResponseWriter, r *http.Request) {
	from, to := qInt(r, "from"), qInt(r, "to")
	if to <= from {
		writeErr(w, 400, errors.New("bad range"))
		return
	}
	al, err := a.source.Alerts(r.Context(), time.UnixMilli(from), time.UnixMilli(to))
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	if al == nil {
		al = []Alert{}
	}
	writeJSON(w, al)
}

func (a *App) hCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name, Reason string
		Level        Level
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	req.Name, req.Reason = strings.TrimSpace(req.Name), strings.TrimSpace(req.Reason)
	if req.Name == "" || req.Reason == "" {
		writeErr(w, 400, errors.New("enter your name and a reason"))
		return
	}
	switch req.Level {
	case LevelChecking, LevelHappened, LevelOfficial:
	default:
		writeErr(w, 400, errors.New("choose a level"))
		return
	}
	in, err := a.store.Create(Incident{Name: req.Name, Reason: req.Reason, Level: req.Level})
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	a.store.Log("lookup_started", &in, "")
	writeJSON(w, in)
}

func (a *App) hGet(w http.ResponseWriter, r *http.Request) {
	in, ok := a.store.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, errors.New("incident not found"))
		return
	}
	writeJSON(w, in)
}

func (a *App) hReopen(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name string }
	_ = readJSON(r, &req)
	in, ok := a.store.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, errors.New("incident not found"))
		return
	}
	who := strings.TrimSpace(req.Name)
	if who == "" {
		writeErr(w, 400, errors.New("enter your name"))
		return
	}
	a.store.Log("lookup_reopened", &in, "reopened by "+who)
	writeJSON(w, in)
}

type camResult struct {
	Camera
	Spans    []Span  `json:"spans"`
	Alerts   []Alert `json:"alerts"`
	HasVideo bool    `json:"hasVideo"`
	Error    string  `json:"error,omitempty"`
}

func (a *App) hSearch(w http.ResponseWriter, r *http.Request) {
	var req struct{ Start, End int64 }
	if err := readJSON(r, &req); err != nil || req.End <= req.Start {
		writeErr(w, 400, errors.New("bad time window"))
		return
	}
	in, ok := a.store.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, errors.New("incident not found"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	cams, err := a.source.Cameras(ctx)
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	from, to := time.UnixMilli(req.Start), time.UnixMilli(req.End)
	alerts, _ := a.source.Alerts(ctx, from, to)
	out := make([]camResult, len(cams))
	var wg sync.WaitGroup
	for i, c := range cams {
		wg.Add(1)
		go func(i int, c Camera) {
			defer wg.Done()
			cr := camResult{Camera: c, Spans: []Span{}, Alerts: []Alert{}}
			if c.Name == "" {
				cr.Name = c.ID
			}
			spans, err := a.source.Coverage(ctx, c.ID, from, to)
			if err != nil {
				cr.Error = err.Error()
			}
			if spans != nil {
				cr.Spans = spans
			}
			cr.HasVideo = len(cr.Spans) > 0
			for _, al := range alerts {
				if al.Camera == c.ID {
					cr.Alerts = append(cr.Alerts, al)
				}
			}
			out[i] = cr
		}(i, c)
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool { return out[i].HasVideo && !out[j].HasVideo })
	a.store.Log("search", &in, fmt.Sprintf("%s to %s", from.Format("2006-01-02 15:04"), to.Format("15:04")))
	res := map[string]any{"cameras": out}
	if t, err := a.source.Oldest(ctx); err == nil && !t.IsZero() {
		res["oldest"] = t.UnixMilli()
	}
	writeJSON(w, res)
}

func (a *App) hAddMoment(w http.ResponseWriter, r *http.Request) {
	var m Moment
	if err := readJSON(r, &m); err != nil {
		writeErr(w, 400, err)
		return
	}
	if m.End <= m.Start || len(m.Cameras) == 0 {
		writeErr(w, 400, errors.New("a moment needs a start, an end after it, and at least one camera"))
		return
	}
	m.ID, m.Exported, m.Files = newID(), false, nil
	m.Label = strings.TrimSpace(m.Label)
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error {
		in.Moments = append(in.Moments, m)
		return nil
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	a.store.Log("moment_added", &in, fmt.Sprintf("Moment %d%s: %s–%s, %d camera(s)", len(in.Moments), labelSuffix(m.Label),
		time.UnixMilli(m.Start).Format("15:04:05"), time.UnixMilli(m.End).Format("15:04:05"), len(m.Cameras)))
	writeJSON(w, in)
}

func (a *App) hDelMoment(w http.ResponseWriter, r *http.Request) {
	mid := r.PathValue("mid")
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error {
		for i, m := range in.Moments {
			if m.ID == mid {
				if m.Exported {
					return errors.New("this moment was already exported and can't be removed")
				}
				in.Moments = append(in.Moments[:i], in.Moments[i+1:]...)
				return nil
			}
		}
		return errors.New("moment not found")
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, in)
}

func (a *App) hAddNote(w http.ResponseWriter, r *http.Request) {
	var n Note
	if err := readJSON(r, &n); err != nil {
		writeErr(w, 400, err)
		return
	}
	n.Text = strings.TrimSpace(n.Text)
	if n.Text == "" || n.Time == 0 {
		writeErr(w, 400, errors.New("type a note first"))
		return
	}
	n.ID = newID()
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error { in.Notes = append(in.Notes, n); return nil })
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Folder != "" {
		_ = a.writeIncidentExtras(r.Context(), &in)
	}
	writeJSON(w, in)
}

func (a *App) hDelNote(w http.ResponseWriter, r *http.Request) {
	nid := r.PathValue("nid")
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error {
		for i, n := range in.Notes {
			if n.ID == nid {
				in.Notes = append(in.Notes[:i], in.Notes[i+1:]...)
				return nil
			}
		}
		return errors.New("note not found")
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, in)
}

func (a *App) hExport(w http.ResponseWriter, r *http.Request) {
	var req struct{ CopyTo string }
	_ = readJSON(r, &req)
	if req.CopyTo != "" {
		ok := false
		for _, d := range destinations() {
			if filepath.Clean(d.Path) == filepath.Clean(req.CopyTo) {
				ok = true
			}
		}
		if !ok {
			writeErr(w, 400, errors.New("that drive isn't available"))
			return
		}
	}
	id := r.PathValue("id")
	in, ok := a.store.Get(id)
	if !ok {
		writeErr(w, 404, errors.New("incident not found"))
		return
	}
	a.jobsMu.Lock()
	if j := a.jobs[id]; j != nil && !j.snapshot().Done {
		a.jobsMu.Unlock()
		writeErr(w, 409, errors.New("this incident is already exporting"))
		return
	}
	job := newExportJob(&in, req.CopyTo)
	job.Incident = id
	if a.jobs == nil {
		a.jobs = map[string]*exportJob{}
	}
	a.jobs[id] = job
	a.jobsMu.Unlock()

	// Runs in the background so the page can show progress; it keeps going if the page is closed.
	// A panic here is caught and shown as a failed export rather than closing the app.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour) // a backstop only; stalls are caught per clip
		defer cancel()
		defer recoverLog("export "+id, func(msg string) {
			job.mu.Lock()
			defer job.mu.Unlock()
			job.Done, job.Error = true, msg
		})
		log.Printf("export %s: started (%d step(s), copy to %q)", id, len(job.Items), req.CopyTo)
		res, err := a.exportIncident(ctx, id, req.CopyTo, job)
		log.Printf("export %s: finished, %d file(s), err=%v, warnings=%q", id, len(res.Files), err, res.Warnings)
		job.mu.Lock()
		defer job.mu.Unlock()
		job.Done = true
		if err != nil {
			job.Error = err.Error()
			return
		}
		job.Result = &res
	}()
	writeJSON(w, job.snapshot())
}

// hExports lists exports for the Exports page: ones running or finished since the app started
// (with live progress), plus every incident exported before, newest first.
func (a *App) hExports(w http.ResponseWriter, r *http.Request) {
	type row struct {
		Incident Incident `json:"incident"`
		Job      *jobView `json:"job,omitempty"`
	}
	a.jobsMu.Lock()
	jobs := map[string]jobView{}
	for id, j := range a.jobs {
		jobs[id] = j.snapshot()
	}
	a.jobsMu.Unlock()
	var out []row
	for _, in := range a.store.List() {
		j, ok := jobs[in.ID]
		if !ok && in.LastExport == 0 {
			continue
		}
		rw := row{Incident: in}
		if ok {
			rw.Job = &j
		}
		out = append(out, rw)
	}
	sort.SliceStable(out, func(i, k int) bool {
		ri, rk := out[i], out[k]
		if (ri.Job != nil && !ri.Job.Done) != (rk.Job != nil && !rk.Job.Done) {
			return ri.Job != nil && !ri.Job.Done // running first
		}
		ti, tk := ri.Incident.LastExport, rk.Incident.LastExport
		if ri.Job != nil {
			ti = max(ti, ri.Job.Started)
		}
		if rk.Job != nil {
			tk = max(tk, rk.Job.Started)
		}
		return ti > tk
	})
	if out == nil {
		out = []row{}
	}
	writeJSON(w, out)
}

// hUpdate reports whether a newer version is on GitHub (?force=1 checks again now).
func (a *App) hUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	writeJSON(w, checkUpdate(ctx, r.URL.Query().Get("force") == "1"))
}

// hUpdateInstall installs the newer version and, if that worked, closes this copy so the new
// one (already started) can take over. The page waits and reloads.
func (a *App) hUpdateInstall(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := a.installUpdate(ctx); err != nil {
		writeErr(w, 400, err)
		return
	}
	a.store.Log("update", nil, "updated from "+version)
	writeJSON(w, map[string]any{"ok": true})
	go func() { time.Sleep(800 * time.Millisecond); os.Exit(0) }()
}

// hExportProgress returns the incident's running (or last) export, or null if there is none.
func (a *App) hExportProgress(w http.ResponseWriter, r *http.Request) {
	a.jobsMu.Lock()
	j := a.jobs[r.PathValue("id")]
	a.jobsMu.Unlock()
	if j == nil {
		writeJSON(w, nil)
		return
	}
	writeJSON(w, j.snapshot())
}

func (a *App) hKeep(w http.ResponseWriter, r *http.Request) {
	var req struct{ Keep bool }
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, err)
		return
	}
	now := time.Now()
	retention := time.Duration(a.settings().RetentionDays) * 24 * time.Hour
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error {
		in.Keep = req.Keep
		if req.Keep {
			in.KeepReviewAt = now.Add(90 * 24 * time.Hour).UnixMilli()
		} else {
			in.KeepReviewAt = 0
			if in.Folder != "" && !in.VideoRemoved {
				in.DeleteAfter = now.Add(retention).UnixMilli()
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	action := "keep_off"
	if req.Keep {
		action = "keep_on"
	}
	a.store.Log(action, &in, "")
	_ = a.writeIncidentExtras(r.Context(), &in)
	writeJSON(w, in)
}

func (a *App) hStillNeeded(w http.ResponseWriter, r *http.Request) {
	in, err := a.store.Update(r.PathValue("id"), func(in *Incident) error {
		in.KeepReviewAt = time.Now().Add(90 * 24 * time.Hour).UnixMilli()
		return nil
	})
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	a.store.Log("keep_reviewed", &in, "still needed")
	writeJSON(w, in)
}

func (a *App) hOpen(w http.ResponseWriter, r *http.Request) {
	in, ok := a.store.Get(r.PathValue("id"))
	if !ok || in.Folder == "" {
		writeErr(w, 404, errors.New("nothing exported yet"))
		return
	}
	if err := openPath(in.Folder); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hGetSettings(w http.ResponseWriter, r *http.Request) {
	s := a.settings()
	hasPass := s.BlueIrisPass != ""
	s.BlueIrisPass = ""
	writeJSON(w, map[string]any{"settings": s, "hasPassword": hasPass, "configDir": configDir()})
}

func (a *App) hSaveSettings(w http.ResponseWriter, r *http.Request) {
	var s Settings
	if err := readJSON(r, &s); err != nil {
		writeErr(w, 400, err)
		return
	}
	old := a.settings()
	if s.NoPass {
		s.BlueIrisPass = "" // the Blue Iris user has no password
	} else if s.BlueIrisPass == "" {
		s.BlueIrisPass = old.BlueIrisPass // blank means "unchanged"
	}
	s.NoPass = false
	if s.Mode != "blueiris" {
		s.Mode = "demo"
	}
	s.ExportRoot = strings.TrimSpace(s.ExportRoot)
	s.fillDefaults()
	st := a.store
	if s.ExportRoot != old.ExportRoot {
		var err error
		if st, err = openStore(s.ExportRoot); err != nil {
			writeErr(w, 400, err)
			return
		}
	}
	if err := saveSettings(s); err != nil {
		writeErr(w, 500, err)
		return
	}
	a.mu.Lock()
	a.cfg, a.source, a.store = s, sourceFor(s), st
	a.mu.Unlock()
	a.camMu.Lock()
	a.camCache = nil
	a.camMu.Unlock()
	a.store.Log("settings_changed", nil, "mode="+s.Mode+" exports="+s.ExportRoot)
	writeJSON(w, map[string]bool{"ok": true})
}

func (a *App) hTestSettings(w http.ResponseWriter, r *http.Request) {
	var s Settings
	if err := readJSON(r, &s); err != nil {
		writeErr(w, 400, err)
		return
	}
	if s.NoPass {
		s.BlueIrisPass = ""
	} else if s.BlueIrisPass == "" {
		s.BlueIrisPass = a.settings().BlueIrisPass
	}
	src := newBlueIrisSource(s.BlueIrisURL, s.BlueIrisUser, s.BlueIrisPass)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cams, err := src.Cameras(ctx)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, map[string]any{"cameras": len(cams)})
}

// labelSuffix is " (label)" for a typed label, or "" for none.
func labelSuffix(l string) string {
	if l = customLabel(l); l != "" {
		return " (" + l + ")"
	}
	return ""
}
