package main

import (
	"context"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type sumBar struct {
	Left, Width float64
	Key, Label  string
	Range       string
	Href        string
}
type sumLane struct {
	Name string
	Bars []sumBar
}
type sumGap struct {
	Left, Width float64
	Text        string
}
type sumNote struct {
	Left       float64
	Time, Text string
	Camera     string
}
type sumMoment struct {
	Key, Label, Range, Duration string
	Cameras                     []string
	Files                       []string
	Clips                       []string
}
type sumTick struct {
	Left  float64
	Label string
}

type summaryData struct {
	In         *Incident
	Title      string
	LevelLabel string
	Created    string
	Zone       string
	Clock      string
	Status     string
	Lanes      []sumLane
	Gaps       []sumGap
	Notes      []sumNote
	Ticks      []sumTick
	Moments    []sumMoment
	Snapshots  []string
	Generated  string
	Version    string
	Mode       string
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%d s", int(d.Seconds()))
	}
	m, s := int(d.Minutes()), int(d.Seconds())%60
	if s == 0 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d min %d s", m, s)
}

func (a *App) writeSummary(ctx context.Context, in *Incident) error {
	cams := a.cameraNames(ctx)
	moments := append([]Moment(nil), in.Moments...)
	sort.SliceStable(moments, func(i, j int) bool { return moments[i].Start < moments[j].Start })

	var t0, t1 int64
	for i, m := range moments {
		if i == 0 || m.Start < t0 {
			t0 = m.Start
		}
		if m.End > t1 {
			t1 = m.End
		}
	}
	pad := max((t1-t0)/30, 5000)
	t0, t1 = t0-pad, t1+pad
	span := float64(max(t1-t0, 1))
	pos := func(t int64) float64 { return float64(t-t0) / span * 100 }
	hhmmss := func(t int64) string { return time.UnixMilli(t).Format("15:04:05") }

	d := summaryData{
		In: in, LevelLabel: in.Level.Label(), Version: version, Mode: a.source.Mode(),
		Title:     in.Reason,
		Created:   time.UnixMilli(in.Created).Format("Mon Jan 2, 2006 3:04 PM"),
		Generated: time.Now().Format("Mon Jan 2, 2006 3:04:05 PM MST"),
	}
	name, off := time.Now().Zone()
	d.Zone = fmt.Sprintf("%s (UTC%+d)", name, off/3600)
	if c := checkClock(ctx); c.Checked {
		switch off := abs(c.OffsetSec); {
		case off < 1:
			d.Clock = "PC clock matched internet time (within 1 s)"
		case c.OffsetSec > 0:
			d.Clock = fmt.Sprintf("PC clock was %.0f s ahead of internet time", off)
		default:
			d.Clock = fmt.Sprintf("PC clock was %.0f s behind internet time", off)
		}
	} else {
		d.Clock = "PC clock could not be checked against internet time"
	}
	switch {
	case in.VideoRemoved:
		d.Status = "Video files were removed by the automatic cleanup. This summary and the snapshots were kept. The original footage may still be in Blue Iris if it has not aged out."
	case in.Keep:
		d.Status = "Marked Keep: excluded from automatic cleanup."
	case in.DeleteAfter > 0:
		d.Status = "Video files in this folder will be deleted automatically after " + time.UnixMilli(in.DeleteAfter).Format("Jan 2, 2006") + ". Copy them elsewhere if they must be kept."
	}

	// lanes: one per camera used, in first-appearance order
	laneIdx := map[string]int{}
	for i, m := range moments {
		key := fmt.Sprint(i + 1)
		var files []string
		for _, f := range m.Files {
			files = append(files, filepath.ToSlash(f))
		}
		sm := sumMoment{Key: key, Label: customLabel(m.Label), Range: hhmmss(m.Start) + " – " + hhmmss(m.End),
			Duration: fmtDur(time.Duration(m.End-m.Start) * time.Millisecond), Files: files}
		for _, cam := range m.Cameras {
			sm.Cameras = append(sm.Cameras, cams[cam])
			if names, err := a.source.ClipNames(ctx, cam, time.UnixMilli(m.Start), time.UnixMilli(m.End)); err == nil {
				for _, n := range names {
					sm.Clips = append(sm.Clips, cams[cam]+": "+n)
				}
			}
			li, ok := laneIdx[cam]
			if !ok {
				li = len(d.Lanes)
				laneIdx[cam] = li
				d.Lanes = append(d.Lanes, sumLane{Name: cams[cam]})
			}
			href := ""
			for _, f := range files {
				if strings.Contains(f, safeName(cams[cam], 40)) {
					href = f
					break
				}
			}
			if in.VideoRemoved {
				href = ""
			}
			d.Lanes[li].Bars = append(d.Lanes[li].Bars, sumBar{
				Left: pos(m.Start), Width: max(pos(m.End)-pos(m.Start), 1.5), Key: key, Label: sm.Label, Range: sm.Range, Href: href,
			})
		}
		d.Moments = append(d.Moments, sm)
	}

	// gaps between moments (on the union of moment ranges)
	var cur Span
	for i, m := range moments {
		if i == 0 {
			cur = Span{m.Start, m.End}
			continue
		}
		if m.Start > cur.End {
			d.Gaps = append(d.Gaps, sumGap{Left: pos(cur.End), Width: pos(m.Start) - pos(cur.End),
				Text: fmt.Sprintf("Gap %s – %s (%s) not exported", hhmmss(cur.End), hhmmss(m.Start), fmtDur(time.Duration(m.Start-cur.End)*time.Millisecond))})
			cur = Span{m.Start, m.End}
		} else {
			cur.End = max(cur.End, m.End)
		}
	}

	for _, n := range in.Notes {
		if n.Time < t0 || n.Time > t1 {
			continue
		}
		d.Notes = append(d.Notes, sumNote{Left: pos(n.Time), Time: hhmmss(n.Time), Text: n.Text, Camera: cams[n.Camera]})
	}
	sort.Slice(d.Notes, func(i, j int) bool { return d.Notes[i].Left < d.Notes[j].Left })

	for i := 0; i <= 3; i++ {
		t := t0 + int64(float64(i)/3*span)
		d.Ticks = append(d.Ticks, sumTick{Left: float64(i) * 100 / 3, Label: time.UnixMilli(t).Format("3:04:05 PM")})
	}

	if entries, err := os.ReadDir(filepath.Join(in.Folder, "snapshots")); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(strings.ToLower(e.Name()), ".jpg") {
				d.Snapshots = append(d.Snapshots, "snapshots/"+e.Name())
			}
		}
	}

	f, err := os.Create(filepath.Join(in.Folder, "summary.html"))
	if err != nil {
		return err
	}
	defer f.Close()
	return summaryTmpl.Execute(f, d)
}

var summaryTmpl = template.Must(template.New("s").Funcs(template.FuncMap{
	"pct": func(f float64) template.CSS { return template.CSS(fmt.Sprintf("%.3f%%", f)) },
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Incident summary – {{.Title}}</title>
<style>
:root{--bg:#fbfaf7;--card:#fff;--text:#1f1e1b;--muted:#6b6962;--line:#e4e1d8;--bar:#e1f5ee;--barb:#0f6e56;--bart:#085041;--note:#993c1d;--track:#f1efe8}
@media (prefers-color-scheme:dark){:root{--bg:#1b1b1a;--card:#232322;--text:#f1efe8;--muted:#b4b2a9;--line:#3a3936;--bar:#085041;--barb:#5dcaa5;--bart:#e1f5ee;--note:#f0997b;--track:#2c2c2a}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:15px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:980px;margin:0 auto;padding:28px 16px 60px}h1{font-size:24px;font-weight:600;margin:0 0 4px}h2{font-size:17px;margin:32px 0 10px}
.meta{color:var(--muted);font-size:14px}.status{margin:16px 0;padding:10px 14px;border:1px solid var(--line);border-radius:8px;background:var(--card);font-size:14px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:10px;margin-top:16px}.kv{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:10px 12px}.kv b{display:block;font-size:12px;color:var(--muted);font-weight:500}
.tl{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:16px}.lane{display:grid;grid-template-columns:130px minmax(0,1fr);gap:12px;align-items:center;margin-bottom:8px}
.ln{font-size:13px;color:var(--muted);text-align:right;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.track{position:relative;height:30px;background:var(--track);border-radius:6px}
.notes{position:relative;height:26px;border-bottom:1px solid var(--line)}
.bar{position:absolute;top:3px;bottom:3px;background:var(--bar);border:1px solid var(--barb);color:var(--bart);border-radius:4px;font-size:12px;padding-left:5px;display:flex;align-items:center;overflow:hidden;white-space:nowrap;text-decoration:none}
.gap{position:absolute;top:0;bottom:0;background:repeating-linear-gradient(135deg,transparent 0 6px,var(--line) 6px 7px)}
.dot{position:absolute;top:7px;width:12px;height:12px;margin-left:-6px;border-radius:50%;background:var(--card);border:2px solid var(--note)}
.ax{position:relative;height:18px;font-size:11px;color:var(--muted)}.ax span{position:absolute;transform:translateX(-50%);white-space:nowrap}.ax span:first-child{transform:none}.ax span:last-child{transform:translateX(-100%)}
#info{margin-top:10px;font-size:13px;color:var(--muted);min-height:20px}
table{width:100%;border-collapse:collapse;background:var(--card);border:1px solid var(--line);border-radius:8px;overflow:hidden;font-size:14px}th,td{text-align:left;padding:8px 10px;border-bottom:1px solid var(--line);vertical-align:top}th{font-size:12px;color:var(--muted);font-weight:500}
.snaps{display:grid;grid-template-columns:repeat(auto-fill,minmax(180px,1fr));gap:8px}.snaps img{width:100%;border-radius:6px;border:1px solid var(--line);display:block}.snaps figcaption{font-size:11px;color:var(--muted);margin-top:2px;word-break:break-all}
small{color:var(--muted)}ul{margin:4px 0;padding-left:18px}
@media print{.tl{break-inside:avoid}body{background:#fff}}
</style></head><body><main>
<h1>{{.Title}}</h1>
<div class="meta">{{.LevelLabel}} · looked up by {{.In.Name}} · started {{.Created}}</div>
{{if .Status}}<div class="status">{{.Status}}</div>{{end}}
<div class="grid">
<div class="kv"><b>Exported by</b>{{.In.Name}}</div>
<div class="kv"><b>Reason</b>{{.In.Reason}}</div>
<div class="kv"><b>Level</b>{{.LevelLabel}}</div>
<div class="kv"><b>Time zone</b>{{.Zone}}</div>
<div class="kv"><b>Clock check</b>{{.Clock}}</div>
</div>

<h2>Timeline</h2>
<div class="tl">
<div class="lane"><div class="ln">Notes</div><div class="notes">{{range .Notes}}<div class="dot" style="left:{{pct .Left}}" data-i="{{.Time}}{{if .Camera}} · {{.Camera}}{{end}} — {{.Text}}"></div>{{end}}</div></div>
{{$gaps := .Gaps}}{{range .Lanes}}<div class="lane"><div class="ln" title="{{.Name}}">{{.Name}}</div><div class="track">
{{range $gaps}}<div class="gap" style="left:{{pct .Left}};width:{{pct .Width}}" data-i="{{.Text}}"></div>{{end}}
{{range .Bars}}<a class="bar" style="left:{{pct .Left}};width:{{pct .Width}}" {{if .Href}}href="{{.Href}}"{{end}} data-i="Moment {{.Key}}{{if .Label}} · {{.Label}}{{end}} · {{.Range}}{{if .Href}} · click to open the clip{{end}}">{{.Key}}</a>{{end}}
</div></div>{{end}}
<div class="lane"><div></div><div class="ax">{{range .Ticks}}<span style="left:{{pct .Left}}">{{.Label}}</span>{{end}}</div></div>
<div id="info">Hover a bar, gap or dot for details.</div>
</div>

<h2>Moments</h2>
<table><tr><th></th><th>Moment</th><th>Time</th><th>Cameras</th><th>Files</th></tr>
{{range .Moments}}<tr><td><b>{{.Key}}</b></td><td>{{if .Label}}{{.Label}}{{else}}<small>—</small>{{end}}</td><td>{{.Range}}<br><small>{{.Duration}}</small></td><td>{{range .Cameras}}{{.}}<br>{{end}}</td>
<td>{{range .Files}}<a href="{{.}}">{{.}}</a><br>{{end}}{{if .Clips}}<small>Original Blue Iris recordings:</small><ul>{{range .Clips}}<li><small>{{.}}</small></li>{{end}}</ul>{{end}}</td></tr>{{end}}
</table>
{{if .Gaps}}<p><small>{{range .Gaps}}{{.Text}}. {{end}}The gaps are still in Blue Iris until they age out.</small></p>{{end}}

{{if .In.Notes}}<h2>Notes</h2><table><tr><th>Time</th><th>Camera</th><th>Note</th></tr>{{range .Notes}}<tr><td>{{.Time}}</td><td>{{.Camera}}</td><td>{{.Text}}</td></tr>{{end}}</table>{{end}}

{{if .Snapshots}}<h2>Snapshots</h2><div class="snaps">{{range .Snapshots}}<figure style="margin:0"><img src="{{.}}" alt=""><figcaption>{{.}}</figcaption></figure>{{end}}</div>{{end}}

<p style="margin-top:32px"><small>Generated {{.Generated}} by Video Security Lookup {{.Version}}{{if eq .Mode "demo"}} (DEMO MODE — not real footage){{end}}. Activity for this incident is in incident-log.csv.</small></p>
</main>
<script>
var info=document.getElementById('info');
document.querySelectorAll('[data-i]').forEach(function(el){el.addEventListener('mouseenter',function(){info.textContent=el.getAttribute('data-i')})});
</script></body></html>`))
