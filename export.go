package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var unsafeChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

func safeName(s string, maxLen int) string {
	s = strings.TrimSpace(unsafeChars.ReplaceAllString(s, " "))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxLen {
		s = strings.TrimSpace(s[:maxLen])
	}
	s = strings.TrimRight(s, ". ")
	if s == "" {
		s = "untitled"
	}
	return s
}

const markerFile = ".vsl-incident"

func incidentStart(in *Incident) time.Time {
	if len(in.Moments) == 0 {
		return time.UnixMilli(in.Created)
	}
	t := in.Moments[0].Start
	for _, m := range in.Moments {
		t = min(t, m.Start)
	}
	return time.UnixMilli(t)
}

type exportResult struct {
	Folder   string   `json:"folder"`
	Files    []string `json:"files"`
	CopiedTo string   `json:"copiedTo,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// estimateBytes is a rough guess (about 4 MB per camera-minute) used for the free-space check.
func estimateBytes(in *Incident) int64 {
	var total int64
	for _, m := range in.Moments {
		if m.Exported {
			continue
		}
		mins := (m.End - m.Start) / 60000
		total += (mins + 1) * int64(len(m.Cameras)) * 4 << 20
	}
	return total
}

// newExportJob lists the steps the person will see: the summary page, each moment on each
// camera (not yet exported), and the copy to another drive if one was chosen.
func newExportJob(in *Incident, copyTo string) *exportJob {
	j := &exportJob{jobView: jobView{Started: time.Now().UnixMilli()}}
	j.Items = append(j.Items, &jobItem{Key: "summary", State: "waiting", Pct: -1})
	for _, m := range in.Moments {
		if m.Exported {
			continue
		}
		for _, cam := range m.Cameras {
			j.Items = append(j.Items, &jobItem{Key: m.ID + "/" + cam, Moment: m.ID, Camera: cam, State: "waiting", Pct: -1,
				VideoSec: float64(m.End-m.Start) / 1000})
		}
	}
	if copyTo != "" {
		j.Items = append(j.Items, &jobItem{Key: "copy", State: "waiting", Pct: -1})
	}
	return j
}

// exportIncident exports every moment not yet exported into the incident's folder under root,
// writes snapshots, the summary page and a copy of the log, then optionally copies the folder elsewhere.
// Progress for each step goes to job (which may be nil).
func (a *App) exportIncident(ctx context.Context, id, copyTo string, job *exportJob) (exportResult, error) {
	var res exportResult
	in, ok := a.store.Get(id)
	if !ok {
		return res, errors.New("incident not found")
	}
	if len(in.Moments) == 0 {
		return res, errors.New("add at least one moment before exporting")
	}
	root := a.settings().ExportRoot
	need := estimateBytes(&in) + 1<<30
	if free, err := diskFree(root); err == nil && free < uint64(need) {
		return res, fmt.Errorf("not enough free space in %s (need about %s, have %s)", root, humanBytes(need), humanBytes(int64(free)))
	}

	folder := in.Folder
	if folder == "" {
		name := fmt.Sprintf("%s %s - %s", incidentStart(&in).Format("2006-01-02 1504"), safeName(in.Reason, 50), safeName(in.Name, 30))
		folder = filepath.Join(root, name)
		for i := 2; ; i++ {
			if _, err := os.Stat(folder); errors.Is(err, os.ErrNotExist) {
				break
			}
			// An earlier export of this same lookup that was cut off (e.g. the app was closed):
			// carry on in its folder rather than starting a "(2)" copy.
			if id, err := os.ReadFile(filepath.Join(folder, markerFile)); err == nil && string(id) == in.ID {
				break
			}
			folder = filepath.Join(root, fmt.Sprintf("%s (%d)", name, i))
		}
	}
	if err := os.MkdirAll(filepath.Join(folder, "snapshots"), 0o755); err != nil {
		return res, err
	}
	if err := os.WriteFile(filepath.Join(folder, markerFile), []byte(in.ID), 0o644); err != nil {
		return res, err
	}
	res.Folder = folder

	// A first summary page right away (so the folder makes sense even mid-export);
	// it is rewritten with the clip links once the videos are done.
	job.start("summary")
	draft := in
	draft.Folder = folder
	job.finish("summary", a.writeIncidentExtras(ctx, &draft))

	cams := a.cameraNames(ctx)
	for mi := range in.Moments {
		m := &in.Moments[mi]
		if m.Exported {
			continue
		}
		name := fmt.Sprintf("Moment %d", mi+1)
		if l := customLabel(m.Label); l != "" {
			name += " " + safeName(l, 50)
		}
		for _, cam := range m.Cameras {
			key := m.ID + "/" + cam
			job.start(key)
			from, to := time.UnixMilli(m.Start), time.UnixMilli(m.End)
			base := fmt.Sprintf("%s - %s %s", name, safeName(cams[cam], 40), from.Format("15-04-05"))
			stepCtx := withProgress(ctx, func(p float64) { job.set(key, func(it *jobItem) { it.Pct = p }) })
			log.Printf("export %s: %s on %s (%s, %ds) starting", id, name, cam, from.Format(time.DateTime), (m.End-m.Start)/1000)
			paths, err := a.source.Export(stepCtx, cam, from, to, filepath.Join(folder, base))
			if err != nil {
				log.Printf("export %s: %s on %s failed: %v", id, name, cam, err)
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s, %s: %v", name, cams[cam], err))
				job.finish(key, err)
				continue
			}
			for _, p := range strings.Split(paths, "\n") {
				rel, _ := filepath.Rel(folder, p)
				m.Files = append(m.Files, rel)
				res.Files = append(res.Files, rel)
			}
			for k, frac := range []float64{0.1, 0.5, 0.9} {
				t := time.UnixMilli(m.Start + int64(float64(m.End-m.Start)*frac))
				jpg, err := a.source.Frame(ctx, cam, t, 360)
				if err != nil {
					continue
				}
				snap := fmt.Sprintf("%d %s %s-%d.jpg", mi+1, safeName(cams[cam], 40), t.Format("15-04-05"), k+1)
				_ = os.WriteFile(filepath.Join(folder, "snapshots", snap), jpg, 0o644)
			}
			job.finish(key, nil)
		}
		m.Exported = true
	}

	now := time.Now()
	retention := time.Duration(a.settings().RetentionDays) * 24 * time.Hour
	updated, err := a.store.Update(id, func(p *Incident) error {
		p.Moments = in.Moments
		p.Folder = folder
		p.LastExport = now.UnixMilli()
		p.DeleteAfter = now.Add(retention).UnixMilli()
		p.VideoRemoved = false
		return nil
	})
	if err != nil {
		return res, err
	}
	a.store.Log("export", &updated, fmt.Sprintf("%d file(s) to %s", len(res.Files), folder))

	if err := a.writeIncidentExtras(ctx, &updated); err != nil {
		res.Warnings = append(res.Warnings, "summary: "+err.Error())
	}

	if copyTo != "" {
		job.start("copy")
		dest := filepath.Join(copyTo, filepath.Base(folder))
		err := copyDir(folder, dest)
		job.finish("copy", err)
		if err != nil {
			res.Warnings = append(res.Warnings, "copy to "+copyTo+" failed: "+err.Error())
		} else {
			res.CopiedTo = dest
			_, _ = a.store.Update(id, func(p *Incident) error { p.CopiedTo = append(p.CopiedTo, dest); return nil })
			a.store.Log("copy", &updated, "copied incident folder to "+dest)
		}
	}
	return res, nil
}

// writeIncidentExtras (re)writes summary.html and the incident's log copy.
func (a *App) writeIncidentExtras(ctx context.Context, in *Incident) error {
	if in.Folder == "" {
		return nil
	}
	if err := writeLogCopy(filepath.Join(in.Folder, "incident-log.csv"), a.store.LogRows(in.ID)); err != nil {
		return err
	}
	return a.writeSummary(ctx, in)
}

func writeLogCopy(path string, rows [][]string) error {
	var b strings.Builder
	b.WriteString(strings.Join(logHeader, ",") + "\r\n")
	for _, r := range rows {
		for i, c := range r {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(`"` + strings.ReplaceAll(c, `"`, `""`) + `"`)
		}
		b.WriteString("\r\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if info.Name() == markerFile {
			return nil // copies are not managed by cleanup
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func humanBytes(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(u), 0
	for v := n / u; v >= u; v /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
