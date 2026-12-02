package main

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"sort"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// demoSource fakes a small Blue Iris install so the app can be tried on any computer.
// Everything is generated from the clock and a hash, so results are stable between runs.
type demoSource struct {
	cams []demoCam
}

type demoCam struct {
	Camera
	hue       int
	triggered bool          // records only around motion events
	offline   time.Duration // no recording during the most recent period of this length
}

const demoRetention = 75 * 24 * time.Hour // deliberately not 90 days, like a size-limited Blue Iris

func newDemoSource() *demoSource {
	mk := func(id, name string, hue int) demoCam {
		return demoCam{Camera: Camera{ID: id, Name: name, Enabled: true}, hue: hue}
	}
	cams := []demoCam{
		mk("Cam1", "Front Entrance", 210),
		mk("Cam2", "Main Lobby", 30),
		mk("Cam3", "North Hallway", 120),
		mk("Cam4", "Stairwell", 280),
		mk("Cam5", "Parking Lot", 190),
		mk("Cam6", "Side Door", 0),
		mk("Cam7", "Fellowship Hall", 60),
		mk("Cam8", "Back Lot", 160),
	}
	cams[5].triggered = true
	cams[7].offline = 50 * time.Hour
	return &demoSource{cams: cams}
}

func (d *demoSource) Mode() string { return "demo" }

func (d *demoSource) Cameras(ctx context.Context) ([]Camera, error) {
	out := make([]Camera, len(d.cams))
	for i, c := range d.cams {
		out[i] = c.Camera
	}
	return out, nil
}

func (d *demoSource) cam(id string) (demoCam, bool) {
	for _, c := range d.cams {
		if c.ID == id {
			return c, true
		}
	}
	return demoCam{}, false
}

func (d *demoSource) Oldest(ctx context.Context) (time.Time, error) {
	t := time.Now().Add(-demoRetention)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()), nil
}

func hash(parts ...any) uint32 {
	h := fnv.New32a()
	fmt.Fprint(h, parts...)
	return h.Sum32()
}

// camAlerts generates the motion events for one camera in [from, to).
func (d *demoSource) camAlerts(c demoCam, from, to time.Time) []Alert {
	oldest, _ := d.Oldest(context.Background())
	now := time.Now()
	var out []Alert
	start := from.Truncate(time.Hour).Add(-time.Hour)
	for h := start; h.Before(to); h = h.Add(time.Hour) {
		x := hash(c.ID, h.Unix())
		hr := h.Hour()
		n := 0
		switch {
		case hr >= 8 && hr < 20:
			n = int(x % 4)
		case hr >= 6 && hr < 22:
			n = int(x % 2)
		default:
			if x%7 == 0 {
				n = 1
			}
		}
		for i := 0; i < n; i++ {
			y := hash(x, i)
			off := time.Duration(y%55)*time.Minute + time.Duration((y>>8)%60)*time.Second
			dur := time.Duration(20+(y>>16)%40) * time.Second
			a0 := h.Add(off)
			a1 := a0.Add(dur)
			if a1.Before(oldest) || a1.After(now) {
				continue
			}
			if c.offline > 0 && a0.After(now.Add(-c.offline)) {
				continue
			}
			if a1.Before(from) || !a0.Before(to) {
				continue
			}
			out = append(out, Alert{Camera: c.ID, Start: ms(a0), End: ms(a1), Memo: "Motion"})
		}
	}
	return out
}

func (d *demoSource) Alerts(ctx context.Context, from, to time.Time) ([]Alert, error) {
	var out []Alert
	for _, c := range d.cams {
		out = append(out, d.camAlerts(c, from, to)...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out, nil
}

func (d *demoSource) Coverage(ctx context.Context, cam string, from, to time.Time) ([]Span, error) {
	c, ok := d.cam(cam)
	if !ok {
		return nil, fmt.Errorf("unknown camera %q", cam)
	}
	oldest, _ := d.Oldest(ctx)
	end := time.Now()
	if c.offline > 0 {
		end = end.Add(-c.offline)
	}
	f, t := ms(from), ms(to)
	if c.triggered {
		var spans []Span
		for _, a := range d.camAlerts(c, from.Add(-time.Minute), to.Add(time.Minute)) {
			s := Span{a.Start - 30000, a.End + 30000}
			if n := len(spans); n > 0 && s.Start <= spans[n-1].End {
				spans[n-1].End = max(spans[n-1].End, s.End)
				continue
			}
			spans = append(spans, s)
		}
		var out []Span
		for _, s := range spans {
			if cs, ok := clampSpan(s, f, t); ok {
				out = append(out, cs)
			}
		}
		return out, nil
	}
	if cs, ok := clampSpan(Span{ms(oldest), ms(end)}, f, t); ok {
		return []Span{cs}, nil
	}
	return nil, nil
}

func covered(spans []Span, t int64) bool {
	for _, s := range spans {
		if t >= s.Start && t < s.End {
			return true
		}
	}
	return false
}

func (d *demoSource) ClipNames(ctx context.Context, cam string, from, to time.Time) ([]string, error) {
	var out []string
	for h := from.Truncate(time.Hour); h.Before(to); h = h.Add(time.Hour) {
		out = append(out, fmt.Sprintf("%s.%s.bvr", cam, h.Format("20060102_150405")))
	}
	return out, nil
}

func (d *demoSource) Export(ctx context.Context, cam string, from, to time.Time, destBase string) (string, error) {
	// Pretend to work for a moment (longer clips take longer) so progress can be seen.
	total := min(1500*time.Millisecond+to.Sub(from)/40, 6*time.Second)
	for step := 1; step <= 10; step++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(total / 10):
		}
		reportProgress(ctx, float64(step*10))
	}
	path := destBase + " (demo placeholder).txt"
	body := fmt.Sprintf("DEMO MODE: no real video.\r\nOn the camera PC this file is an MP4 exported by Blue Iris.\r\n\r\nCamera: %s\r\nFrom:   %s\r\nTo:     %s\r\n",
		cam, from.Format(time.RFC1123), to.Format(time.RFC1123))
	return path, os.WriteFile(path, []byte(body), 0o644)
}

// ---- frame drawing ----

func (d *demoSource) Frame(ctx context.Context, cam string, t time.Time, height int) ([]byte, error) {
	c, ok := d.cam(cam)
	if !ok {
		return nil, fmt.Errorf("unknown camera %q", cam)
	}
	spans, _ := d.Coverage(ctx, cam, t.Add(-time.Second), t.Add(time.Second))
	if !covered(spans, ms(t)) {
		return nil, errNoVideo
	}
	if height <= 0 || height > 720 {
		height = 360
	}
	width := height * 16 / 9
	img := image.NewRGBA(image.Rect(0, 0, width, height))

	night := t.Hour() < 6 || t.Hour() >= 20
	wall := hsl(c.hue, 0.25, 0.62)
	floor := hsl(c.hue, 0.18, 0.40)
	fill(img, image.Rect(0, 0, width, height*62/100), wall)
	fill(img, image.Rect(0, height*62/100, width, height), floor)

	// fixed scenery per camera: doors / windows
	seed := hash(c.ID)
	for i := 0; i < 3; i++ {
		s := hash(seed, i)
		x := int(s%70) * width / 100
		w := width * int(8+s>>8%10) / 100
		top := height * int(15+s>>12%20) / 100
		fill(img, image.Rect(x, top, x+w, height*62/100), hsl(c.hue+40, 0.2, 0.30+float64(i)*0.08))
	}

	// people walking through during motion events
	alerts := d.camAlerts(c, t.Add(-2*time.Minute), t.Add(time.Second))
	for i, a := range alerts {
		if ms(t) < a.Start || ms(t) >= a.End {
			continue
		}
		p := float64(ms(t)-a.Start) / float64(a.End-a.Start)
		if hash(a.Start)%2 == 0 {
			p = 1 - p
		}
		px := int(float64(width) * (0.08 + 0.84*p))
		ph := height * 34 / 100
		base := height * 80 / 100
		body := hsl(int(hash(a.Start, i)%360), 0.55, 0.45)
		fill(img, image.Rect(px-ph/7, base-ph*75/100, px+ph/7, base), body)
		fill(img, image.Rect(px-ph/9, base-ph, px+ph/9, base-ph*78/100), color.RGBA{230, 190, 160, 255})
	}

	if night {
		for i := 0; i < len(img.Pix); i += 4 {
			g := (uint16(img.Pix[i]) + uint16(img.Pix[i+1]) + uint16(img.Pix[i+2])) / 3 * 55 / 100
			img.Pix[i], img.Pix[i+1], img.Pix[i+2] = uint8(g), uint8(g), uint8(g)
		}
	}

	scale := max(1, height/180)
	label := fmt.Sprintf("%s  %s", c.Name, t.Format("2006-01-02 15:04:05"))
	fill(img, image.Rect(0, 0, width, 13*scale+8), color.RGBA{0, 0, 0, 140})
	drawText(img, 4, 4, label, scale, color.White)
	drawText(img, width-len("DEMO")*7*scale-6, height-13*scale-6, "DEMO", scale, color.RGBA{255, 255, 255, 200})

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 72}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fill(img *image.RGBA, r image.Rectangle, c color.Color) {
	draw.Draw(img, r, &image.Uniform{c}, image.Point{}, draw.Over)
}

func drawText(dst *image.RGBA, x, y int, s string, scale int, c color.Color) {
	w := len(s) * 7
	small := image.NewRGBA(image.Rect(0, 0, w, 13))
	dr := font.Drawer{Dst: small, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(0, 11)}
	dr.DrawString(s)
	for sy := 0; sy < 13; sy++ {
		for sx := 0; sx < w; sx++ {
			px := small.RGBAAt(sx, sy)
			if px.A == 0 {
				continue
			}
			fill(dst, image.Rect(x+sx*scale, y+sy*scale, x+(sx+1)*scale, y+(sy+1)*scale), px)
		}
	}
}

func hsl(h int, s, l float64) color.RGBA {
	h = ((h % 360) + 360) % 360
	c := (1 - abs(2*l-1)) * s
	x := c * (1 - abs(float64(h/60%2)+float64(h%60)/60-1))
	m := l - c/2
	var r, g, b float64
	switch h / 60 {
	case 0:
		r, g = c, x
	case 1:
		r, g = x, c
	case 2:
		g, b = c, x
	case 3:
		g, b = x, c
	case 4:
		r, b = x, c
	default:
		r, b = c, x
	}
	return color.RGBA{uint8((r + m) * 255), uint8((g + m) * 255), uint8((b + m) * 255), 255}
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}
