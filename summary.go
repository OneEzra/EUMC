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
	Thumb                       string // a snapshot from this moment (relative path), if there is one
	Play                        string // the first video file, for the thumbnail's play button
	Videos                      []sumVideo
	Clips                       []string
	Removed                     bool
}
type sumVideo struct {
	Camera, File string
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

	// Moments keep the number they have in the app (capture order), even though they are
	// listed here by time. The number is also at the start of each exported file name.
	number := map[string]int{}
	for i, m := range in.Moments {
		number[m.ID] = i + 1
	}

	// lanes: one per camera used, in first-appearance order
	laneIdx := map[string]int{}
	for _, m := range moments {
		n := number[m.ID]
		key := fmt.Sprint(n)
		var files []string
		for _, f := range m.Files {
			files = append(files, filepath.ToSlash(f))
		}
		sm := sumMoment{Key: key, Label: customLabel(m.Label), Range: hhmmss(m.Start) + " – " + hhmmss(m.End),
			Duration: fmtDur(time.Duration(m.End-m.Start) * time.Millisecond), Removed: in.VideoRemoved}
		for _, cam := range m.Cameras {
			// the middle of the three snapshots taken at export (same name the export used)
			if sm.Thumb == "" {
				t := time.UnixMilli(m.Start + (m.End-m.Start)/2)
				snap := fmt.Sprintf("snapshots/%d %s %s-2.jpg", n, safeName(cams[cam], 40), t.Format("15-04-05"))
				if _, err := os.Stat(filepath.Join(in.Folder, filepath.FromSlash(snap))); err == nil {
					sm.Thumb = snap
				}
			}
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
			if href != "" {
				sm.Videos = append(sm.Videos, sumVideo{Camera: cams[cam], File: href})
				if sm.Play == "" {
					sm.Play = href
				}
			} else {
				sm.Videos = append(sm.Videos, sumVideo{Camera: cams[cam]})
			}
			d.Lanes[li].Bars = append(d.Lanes[li].Bars, sumBar{
				Left: pos(m.Start), Width: max(pos(m.End)-pos(m.Start), 1.5), Key: key, Label: sm.Label,
				Range: sm.Range + " · " + sm.Duration, Href: href,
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
a{color:inherit}
.clock{margin-top:4px;font-size:12px;color:var(--muted)}
.moments{display:grid;gap:10px}
.mom{display:grid;grid-template-columns:200px minmax(0,1fr);gap:16px;background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px}
.mthumb{position:relative;aspect-ratio:16/9;border-radius:6px;overflow:hidden;background:var(--track)}
.mthumb a{display:block;width:100%;height:100%;color:#fff}
.mthumb img,.mthumb .noimg{width:100%;height:100%;object-fit:cover;display:block}
.mkey{position:absolute;left:6px;top:6px;min-width:22px;height:22px;padding:0 6px;border-radius:6px;background:rgba(20,18,50,.75);color:#fff;font-size:12px;font-weight:700;display:grid;place-items:center}
.play{position:absolute;left:50%;top:50%;width:46px;height:46px;margin:-23px 0 0 -23px;border-radius:50%;background:rgba(0,0,0,.55);border:2px solid rgba(255,255,255,.85)}
.play::after{content:"";position:absolute;left:18px;top:13px;border-left:14px solid #fff;border-top:9px solid transparent;border-bottom:9px solid transparent}
.mthumb a:hover .play{background:rgba(0,0,0,.75)}
.mhead{display:flex;gap:6px;align-items:baseline;flex-wrap:wrap;font-size:16px}.mhead span{color:var(--muted)}.mhead .mdur{margin-left:auto;color:var(--text);font-weight:600}
.mtime{color:var(--muted);font-size:14px;margin:2px 0 8px}
.vid{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin:6px 0}
.playbtn{display:inline-block;padding:5px 12px;border-radius:7px;background:var(--barb);color:var(--bg);text-decoration:none;font-weight:600;font-size:14px}
.playbtn:hover{filter:brightness(1.08)}
.vcam{font-weight:500}.fname{font-size:12px;color:var(--muted);word-break:break-all}.gone{font-size:13px;color:var(--muted)}
details{margin-top:6px;font-size:13px;color:var(--muted)}summary{cursor:pointer}
@media (max-width:600px){.mom{grid-template-columns:1fr}}
@media print{.tl{break-inside:avoid}body{background:#fff}}
</style></head><body><main>
<h1>{{.Title}}</h1>
<div class="meta">{{.LevelLabel}} · looked up by {{.In.Name}} · started {{.Created}}</div>
{{if .Status}}<div class="status">{{.Status}}</div>{{end}}
<div class="grid">
<div class="kv"><b>Level</b>{{.LevelLabel}}</div>
<div class="kv"><b>Reason</b>{{.In.Reason}}</div>
<div class="kv"><b>Exported by</b>{{.In.Name}}</div>
<div class="kv"><b>Time zone</b>{{.Zone}}<div class="clock">{{.Clock}}</div></div>
</div>

<h2>Timeline</h2>
<div class="tl">
{{if .Notes}}<div class="lane"><div class="ln">Notes</div><div class="notes">{{range .Notes}}<div class="dot" style="left:{{pct .Left}}" data-i="Note at {{.Time}}{{if .Camera}} · {{.Camera}}{{end}}: {{.Text}}"></div>{{end}}</div></div>{{end}}
{{$gaps := .Gaps}}{{range .Lanes}}<div class="lane"><div class="ln" title="{{.Name}}">{{.Name}}</div><div class="track">
{{range $gaps}}<div class="gap" style="left:{{pct .Left}};width:{{pct .Width}}" data-i="{{.Text}}"></div>{{end}}
{{range .Bars}}<a class="bar" style="left:{{pct .Left}};width:{{pct .Width}}" {{if .Href}}href="{{.Href}}"{{end}} data-i="Moment {{.Key}}{{if .Label}} · {{.Label}}{{end}} · {{.Range}}{{if .Href}} · click to open the clip{{end}}">{{.Key}}</a>{{end}}
</div></div>{{end}}
<div class="lane"><div></div><div class="ax">{{range .Ticks}}<span style="left:{{pct .Left}}">{{.Label}}</span>{{end}}</div></div>
<div id="info">Point at a moment for details; click it to play the clip.</div>
</div>

<h2>Moments</h2>
<div class="moments">
{{range .Moments}}<div class="mom">
<div class="mthumb">{{if .Play}}<a href="{{.Play}}" title="Play moment {{.Key}}">{{end}}{{if .Thumb}}<img src="{{.Thumb}}" alt="Snapshot from moment {{.Key}}">{{else}}<div class="noimg"></div>{{end}}<span class="mkey">{{.Key}}</span>{{if .Play}}<span class="play" aria-hidden="true"></span></a>{{end}}</div>
<div class="mbody">
<div class="mhead"><b>Moment {{.Key}}</b>{{if .Label}} <span>· {{.Label}}</span>{{end}}<span class="mdur">{{.Duration}}</span></div>
<div class="mtime">{{.Range}}</div>
<div class="vids">{{range .Videos}}<div class="vid">{{if .File}}<a class="playbtn" href="{{.File}}">▶ Play</a>{{else}}<span class="gone">{{if $.In.VideoRemoved}}Video removed by cleanup{{else}}No video saved{{end}}</span>{{end}} <span class="vcam">{{.Camera}}</span>{{if .File}} <span class="fname">{{.File}}</span>{{end}}</div>{{end}}</div>
{{if .Clips}}<details><summary>Original Blue Iris recordings</summary><ul>{{range .Clips}}<li>{{.}}</li>{{end}}</ul></details>{{end}}
</div></div>{{end}}
</div>
{{if .Gaps}}<p><small>{{range .Gaps}}{{.Text}}. {{end}}The gaps are still in Blue Iris until they age out.</small></p>{{end}}

{{if .In.Notes}}<h2>Notes</h2><table><tr><th>Time</th><th>Camera</th><th>Note</th></tr>{{range .Notes}}<tr><td>{{.Time}}</td><td>{{.Camera}}</td><td>{{.Text}}</td></tr>{{end}}</table>{{end}}

{{if .Snapshots}}<h2>Snapshots</h2><div class="snaps">{{range .Snapshots}}<figure style="margin:0"><img src="{{.}}" alt=""><figcaption>{{.}}</figcaption></figure>{{end}}</div>{{end}}

<p style="margin-top:32px"><small>Generated {{.Generated}} by Video Security Lookup {{.Version}}{{if eq .Mode "demo"}} (DEMO MODE — not real footage){{end}}. Activity for this incident is in incident-log.csv.</small></p>
</main>
<script>
var info=document.getElementById('info');
document.querySelectorAll('[data-i]').forEach(function(el){el.addEventListener('mouseenter',function(){info.textContent=el.getAttribute('data-i')})});
</script></body></html>`))
