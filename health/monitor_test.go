package health

import (
	"encoding/json"
	"image"
	"image/color"
	"testing"
	"time"
)

func picture(w int, shift int, noise int, soft bool) *image.Gray {
	p := image.NewGray(image.Rect(3, 5, 3+w, 5+w*9/16))
	for y := range p.Rect.Dy() {
		for x := range w {
			u := x + shift
			v := 50 + ((u/31*137 + y/28*83 + (u/31)*(y/28)*53) % 135)
			if !soft {
				v += ((u/2+y/2)%2)*36 - 18
			}
			v += ((x*17 + y*11 + noise) % 9) - 4
			p.SetGray(x+3, y+5, color.Gray{Y: byte(v)})
		}
	}
	return p
}

func solid(v byte) image.Image {
	p := image.NewGray(image.Rect(0, 0, 640, 360))
	for i := range p.Pix {
		p.Pix[i] = v
	}
	return p
}

var start = time.Unix(1_750_000_000, 0)

func tick(m *Monitor, i int, img image.Image, duplicate bool) Report {
	return m.Observe(Sample{At: start.Add(time.Duration(i) * time.Second), Image: img, Repeated: duplicate})
}
func TestPersistentChange(t *testing.T) {
	base := picture(640, 0, 0, false)
	for _, tc := range []struct {
		issue Issue
		img   image.Image
	}{
		{Black, solid(3)}, {White, solid(252)}, {Obstructed, solid(110)},
		{Blurred, picture(640, 0, 0, true)}, {Moved, picture(640, 127, 0, false)},
		{Resolution, picture(320, 0, 0, false)},
	} {
		t.Run(string(tc.issue), func(t *testing.T) {
			var m Monitor
			for i := range 32 {
				if r := tick(&m, i, base, i != 0); r.Issue != "" {
					t.Fatal(r)
				}
			}
			for i := 32; i <= 91; i++ {
				r := tick(&m, i, tc.img, i > 32)
				if i < 40 && r.Issue != "" {
					t.Fatal("too soon", r)
				}
				if i == 91 && r.Issue != tc.issue {
					t.Fatal(r.Issue, measure(tc.img).contrast, measure(tc.img).detail, correlation(m.prev, m.base))
				}
			}
			if tick(&m, 92, base, false).Issue != tc.issue {
				t.Fatal("one frame cleared warning")
			}
			for i := 93; i <= 101; i++ {
				tick(&m, i, base, true)
			}
			if m.report.Issue != "" {
				t.Fatal("still active", m.report)
			}
		})
	}
}

func TestQuietViewNoiseAndFreeze(t *testing.T) {
	p := picture(640, 0, 0, false)
	var m Monitor
	for i := range 180 {
		if r := tick(&m, i, p, i > 0); r.Issue != "" {
			t.Fatal("static startup", r)
		}
	}
	for i := 180; i <= 200; i++ {
		if r := tick(&m, i, picture(640, 0, i*3, false), false); r.Issue != "" {
			t.Fatal("noise", r)
		}
	}
	last := picture(640, 0, 200*3, false)
	for i := 201; i <= 304; i++ {
		tick(&m, i, last, true)
	}
	if m.report.Issue != Frozen {
		t.Fatal(m.report)
	}
	serialized, _ := json.Marshal(m)
	if string(serialized) != "{\"Interval\":0}" {
		t.Fatal("private monitor data")
	}
	before := m.report
	if m.Observe(Sample{}) != before || tick(&m, 240, solid(10), false) != before {
		t.Fatal("time reversal")
	}
	for i := 305; i <= 316; i++ {
		tick(&m, i, picture(640, 0, i, false), false)
	}
	if m.report.Issue != "" {
		t.Fatal("did not recover")
	}
	m.Reset()
	for i := range 21 {
		m.Observe(Sample{At: start.Add(time.Duration(i) * time.Second), Image: p, HasPTS: true})
	}
	if m.report.Issue != Frozen {
		t.Fatal("stalled PTS", m.report)
	}
	if tick(&m, 400, p, true).Issue != "" {
		t.Fatal("long outage must reset baseline")
	}
}

func TestArrivalInstabilityAndRecovery(t *testing.T) {
	var m Monitor
	p := picture(320, 0, 0, false)
	for _, i := range []int{0, 1, 6, 7, 8, 13, 14, 20} {
		tick(&m, i, p, true)
	}
	if m.report.Issue != Unstable {
		t.Fatal(m.report)
	}
	for i := 21; i <= 70; i++ {
		tick(&m, i, p, true)
	}
	if m.report.Issue != "" {
		t.Fatal(m.report)
	}
	for i := 71; i < 74; i++ {
		m.Observe(Sample{At: start.Add(time.Duration(i) * time.Second), Image: p, DecoderRestart: true})
	}
	if m.report.Issue != Unstable {
		t.Fatal("missed decoder restarts")
	}
}

func TestLightAndForeground(t *testing.T) {
	var m Monitor
	p := picture(640, 0, 0, false)
	q := picture(640, 0, 0, false)
	for i := range q.Pix {
		q.Pix[i] += 21
	}
	for y := 70; y < 280; y++ {
		for x := 100; x < 230; x++ {
			q.SetGray(x, y, color.Gray{Y: 65})
		}
	}
	for i := range 32 {
		tick(&m, i, p, i > 0)
	}
	for i := 32; i < 185; i++ {
		if r := tick(&m, i, q, i > 32); r.Issue != "" {
			t.Fatal(r)
		}
	}
}

func FuzzMonitor(f *testing.F) {
	f.Add([]byte{0, 1, 1, 1, 1, 1, 1, 1, 255, 255, 255, 255})
	f.Add([]byte{1, 1, 0, 9, 4, 0, 0, 8})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 2 || len(data) > 128 {
			return
		}
		var m Monitor
		img := image.NewGray(image.Rect(7, 11, 8+int(data[0]), 12+int(data[1])))
		at := start
		for i, v := range data {
			img.Pix[i%len(img.Pix)] = v
			at = at.Add(time.Duration(int(v%9)-1) * time.Second)
			s := Sample{Image: img, At: at, DecoderRestart: v == 255, Repeated: v%2 == 0, HasPTS: true, PTS: time.Duration(v)}
			got := m.Observe(s)
			if got != m.Observe(s) || got.Since.After(m.last) {
				t.Fatal("non-monotonic report")
			}
		}
	})
}

func BenchmarkMonitor(b *testing.B) {
	p := image.NewYCbCr(image.Rect(0, 0, 640, 360), image.YCbCrSubsampleRatio420)
	for i := range p.Y {
		p.Y[i] = byte(i)
	}
	var m Monitor
	b.ReportAllocs()
	for b.Loop() {
		m.Observe(Sample{At: m.last.Add(time.Second), Image: p, Repeated: true})
	}
}
