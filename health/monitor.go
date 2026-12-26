// Package health estimates persistent changes in decoded video locally.
// Use one Monitor per fixed view, after privacy filtering, from one goroutine.
// A warning is advisory. Neither a warning nor its absence proves liveness.
package health

import (
	"image"
	"math"
	"time"
)

// Issue is a closed, non-identifying observation about a stream.
type Issue string

const (
	Frozen     Issue = "frozen"
	Black      Issue = "black"
	White      Issue = "white"
	Obstructed Issue = "obstructed"
	Blurred    Issue = "blurred"
	Moved      Issue = "moved"
	Resolution Issue = "resolution"
	Unstable   Issue = "unstable"
)

type Sample struct {
	At             time.Time   // local monotonic arrival time
	Image          image.Image // already decoded, never retained
	Repeated       bool        // identical consecutive encoded samples, if available
	HasPTS         bool        // only set for actual source timestamps, before resampling
	PTS            time.Duration
	DecoderRestart bool
}

// Report deliberately excludes frames, signatures and source timestamps.
type Report struct {
	Issue Issue     `json:"issue,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

// Monitor is ready to use at its zero value for 1–2 samples per second.
// Set Interval before the first sample if using a different cadence.
type Monitor struct {
	Interval                              time.Duration
	last, ready, still, stalled, activeAt time.Time
	prev, base                            signature
	prevPTS                               time.Duration
	hasPTS                                bool
	good, activeCount                     int
	gaps                                  [3]time.Time
	candidate                             Issue
	start, clear                          time.Time
	count                                 int
	report                                Report
}

func (m *Monitor) Reset() { *m = Monitor{Interval: m.Interval} }

// Observe ignores invalid or out-of-order samples. Silence is handled by
// the host's deadline, since a decoder cannot report its own absence.
func (m *Monitor) Observe(s Sample) Report {
	if s.At.IsZero() || !s.At.After(m.last) || s.Image == nil || s.Image.Bounds().Empty() {
		return m.report
	}
	now := s.At
	interval := m.Interval
	if interval <= 0 || interval > time.Minute {
		interval = time.Second
	}
	gap := now.Sub(m.last)
	if !m.last.IsZero() && gap > max(2*time.Minute, 8*interval) {
		m.Reset()
	}
	discontinuity := s.DecoderRestart || !m.last.IsZero() && gap > max(2500*time.Millisecond, interval*3)
	if discontinuity {
		m.gaps = [3]time.Time{m.gaps[1], m.gaps[2], now}
		m.still, m.stalled, m.activeAt = time.Time{}, time.Time{}, time.Time{}
		m.activeCount = 0
		m.candidate, m.count = "", 0
		m.clear = time.Time{}
	}
	f := measure(s.Image)
	same := !m.last.IsZero() && !discontinuity && f.width == m.prev.width && f.height == m.prev.height && f.cells == m.prev.cells
	if !same || !s.Repeated {
		m.still = time.Time{}
	} else if m.still.IsZero() {
		m.still = m.last
	}
	if !same || !s.HasPTS || !m.hasPTS || s.PTS != m.prevPTS {
		m.stalled = time.Time{}
	} else if m.stalled.IsZero() {
		m.stalled = m.last
	}
	// Require distributed temporal variation before treating disappearance of
	// sensor noise as evidence. A still camera at startup has no such baseline.
	if !same && !m.last.IsZero() && !discontinuity && changing(f, m.prev) {
		m.activeCount = min(12, m.activeCount+1)
		if m.activeCount >= 8 {
			m.activeAt = now
		}
	} else if !s.Repeated {
		m.activeCount = max(0, m.activeCount-1)
	}
	m.prev, m.last, m.hasPTS, m.prevPTS = f, now, s.HasPTS, s.PTS

	var issue Issue
	delay := 15 * time.Second
	switch {
	case f.dark >= cells*98/100:
		issue = Black
	case f.bright >= cells*98/100:
		issue = White
	case !m.stalled.IsZero() && now.Sub(m.stalled) >= 12*time.Second:
		issue = Frozen
		delay = 3 * time.Second
	case !m.gaps[0].IsZero() && now.Sub(m.gaps[0]) <= max(45*time.Second, 10*interval):
		issue = Unstable
		delay = 0
	case !m.ready.IsZero() && m.good >= 10 && now.Sub(m.ready) >= 20*time.Second:
		switch {
		case f.width*f.height < m.base.width*m.base.height*0.55:
			issue = Resolution
		case f.contrast < 6 && m.base.contrast > 19 && f.detail < 3:
			issue = Obstructed
		case m.base.detail > 7 && f.detail < m.base.detail*.27 && f.contrast > m.base.contrast*.52 && correlation(f, m.base) > .48:
			issue = Blurred
			delay = 25 * time.Second
		case f.contrast > 14 && m.base.contrast > 14 && correlation(f, m.base) < .28 && displaced(f, m.base):
			issue = Moved
			delay = 45 * time.Second
		}
	}
	if issue == "" && !m.still.IsZero() && !m.activeAt.IsZero() && m.still.Sub(m.activeAt) <= 6*interval && now.Sub(m.still) >= 85*time.Second {
		issue = Frozen
		delay = 5 * time.Second
	}
	// Establish the reference only from usable images. A restart of this
	// monitor or an intentional view change must start a new baseline.
	if issue == "" && f.contrast > 12 && (m.ready.IsZero() || m.good < 10 || now.Sub(m.ready) < 20*time.Second) {
		if m.ready.IsZero() {
			m.ready = now
		}
		m.good++
		m.base = f
	}
	if issue != m.candidate {
		m.candidate, m.start, m.count = issue, now, 0
	}
	m.count++
	if issue == "" {
		if m.clear.IsZero() {
			m.clear = now
		}
		if m.count >= 3 && now.Sub(m.clear) >= 6*time.Second {
			m.report = Report{}
		}
	} else {
		m.clear = time.Time{}
		if (issue == Unstable || m.count >= 3) && now.Sub(m.start) >= delay && m.report.Issue != issue {
			m.report = Report{Issue: issue, Since: m.start}
		}
	}
	return m.report
}

const columns, rows = 48, 27
const cells = columns * rows

type signature struct {
	cells                                 [cells]uint8
	width, height, mean, contrast, detail float64
	dark, bright                          int
}

func luma(img image.Image, x, y int) int {
	switch p := img.(type) {
	case *image.YCbCr:
		return int(p.Y[p.YOffset(x, y)])
	case *image.Gray:
		return int(p.GrayAt(x, y).Y)
	case *image.RGBA:
		c := p.RGBAAt(x, y)
		return (77*int(c.R) + 150*int(c.G) + 29*int(c.B)) >> 8
	}
	r, g, b, _ := img.At(x, y).RGBA()
	return int((r*77 + g*150 + b*29) >> 16)
}

// A bounded grid measures both scene layout and fine local contrast.
func measure(img image.Image) signature {
	b := img.Bounds()
	f := signature{width: float64(b.Dx()), height: float64(b.Dy())}
	var sum, squares, edges int
	for j := 0; j < rows; j++ {
		y := b.Min.Y + (j*2+1)*b.Dy()/(2*rows)
		for i := 0; i < columns; i++ {
			x := b.Min.X + (i*2+1)*b.Dx()/(2*columns)
			v := luma(img, x, y)
			f.cells[j*columns+i] = uint8(v)
			if v < 9 {
				f.dark++
			}
			if v > 246 {
				f.bright++
			}
			sum += v
			squares += v * v
			edges += abs(v-luma(img, min(x+2, b.Max.X-1), y)) + abs(v-luma(img, x, min(y+2, b.Max.Y-1)))
		}
	}
	f.mean = float64(sum) / cells
	f.contrast = math.Sqrt(max(0, float64(squares)/cells-f.mean*f.mean))
	f.detail = float64(edges) / (2 * cells)
	return f
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func changing(a, b signature) bool {
	var blocks [4]int
	for i, v := range a.cells {
		if abs(int(v)-int(b.cells[i])) >= 2 {
			blocks[i*4/cells]++
		}
	}
	return min(blocks[0], blocks[1], blocks[2], blocks[3]) >= cells/80
}
func correlation(a, b signature) float64 {
	var total int
	for i, v := range a.cells {
		total += int(v) * int(b.cells[i])
	}
	return (float64(total)/cells - a.mean*b.mean) / max(1, a.contrast*b.contrast)
}
func displaced(a, b signature) bool {
	// A broad structural change must affect every quadrant. A localized
	// foreground object and a uniform exposure change should not trigger it.
	var changed [4]int
	for i, v := range a.cells {
		if math.Abs((float64(v)-a.mean)/a.contrast-(float64(b.cells[i])-b.mean)/b.contrast) > .7 {
			q := 2*(i/columns*2/rows) + (i%columns)*2/columns
			changed[q]++
		}
	}
	return min(changed[0], changed[1], changed[2], changed[3]) >= cells/12
}
