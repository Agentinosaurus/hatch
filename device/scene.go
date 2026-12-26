package device

import (
	"math"
	"strconv"
	"time"
)

const (
	tt   = "http://www.onvif.org/ver10/schema"
	wsnt = "http://docs.oasis-open.org/wsn/b-2"
)

// Scene carries time-stamped claims from one selected source. Coordinates
// are in the camera's native space. Missing fields are unknown.
type Scene struct {
	ONVIF ONVIFScene `json:"onvif"`
}
type ONVIFScene struct {
	ProfileM  []Frame `json:"profileM,omitempty"`
	Analytics []Frame `json:"analytics,omitempty"`
	Events    []Event `json:"events,omitempty"`
}
type Frame struct {
	UTC       time.Time `json:"utc"`
	Source    string    `json:"source,omitempty"`
	Translate *Point    `json:"translate,omitempty"`
	Scale     *Point    `json:"scale,omitempty"`
	Objects   []Object  `json:"objects"`
}
type Object struct {
	ID        string    `json:"id"`
	Classes   []Class   `json:"classes,omitempty"`
	Box       *Box      `json:"box,omitempty"`
	Center    *Point    `json:"center,omitempty"`
	Polygons  [][]Point `json:"polygons,omitempty"`
	Translate *Point    `json:"translate,omitempty"`
	Scale     *Point    `json:"scale,omitempty"`
}
type Class struct {
	Type       string   `json:"type"`
	Likelihood *float64 `json:"likelihood,omitempty"`
}
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type Box struct {
	Left   float64 `json:"left"`
	Top    float64 `json:"top"`
	Right  float64 `json:"right"`
	Bottom float64 `json:"bottom"`
}

type Event struct {
	UTC       time.Time `json:"utc"`
	Topic     string    `json:"topic"`
	Operation string    `json:"operation,omitempty"`
	Source    []Item    `json:"source,omitempty"`
	Key       []Item    `json:"key,omitempty"`
	Data      []Item    `json:"data,omitempty"`
}
type Item struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func number(s string) (float64, error) {
	v, e := strconv.ParseFloat(s, 64)
	if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, ErrMalformed
	}
	return v, nil
}
func point(n *element) (*Point, error) {
	if n == nil {
		return nil, nil
	}
	x, e := number(n.attr("x"))
	if e != nil {
		return nil, e
	}
	y, e := number(n.attr("y"))
	if e != nil {
		return nil, e
	}
	return &Point{x, y}, nil
}

func parseObject(n *element) (Object, error) {
	o := Object{ID: n.attr("ObjectId")}
	if !clean(o.ID, 128) || o.ID == "" {
		return o, ErrMalformed
	}
	a := n.child(tt, "Appearance")
	tr := a.child(tt, "Transformation")
	var e error
	o.Translate, e = point(tr.child(tt, "Translate"))
	if e != nil {
		return o, e
	}
	o.Scale, e = point(tr.child(tt, "Scale"))
	if e != nil {
		return o, e
	}
	if classes := a.child(tt, "Class"); classes != nil {
		for _, c := range classes.children {
			kind, raw := c.value(), c.attr("Likelihood")
			if c.is(tt, "ClassCandidate") {
				kind, raw = c.child(tt, "Type").value(), c.child(tt, "Likelihood").value()
			} else if !c.is(tt, "Type") {
				continue
			}
			v := Class{Type: kind}
			if !clean(v.Type, 128) || v.Type == "" || len(o.Classes) >= 32 {
				return o, ErrMalformed
			}
			if raw != "" {
				p, e := number(raw)
				if e != nil || p < 0 || p > 1 {
					return o, ErrMalformed
				}
				v.Likelihood = &p
			}
			o.Classes = append(o.Classes, v)
		}
	}
	shape := a.child(tt, "Shape")
	if b := shape.child(tt, "BoundingBox"); b != nil {
		box := &Box{}
		for k, ptr := range map[string]*float64{"left": &box.Left, "top": &box.Top, "right": &box.Right, "bottom": &box.Bottom} {
			v, e := number(b.attr(k))
			if e != nil {
				return o, e
			}
			*ptr = v
		}
		o.Box = box
	}
	o.Center, e = point(shape.child(tt, "CenterOfGravity"))
	if e != nil {
		return o, e
	}
	if shape == nil {
		return o, nil
	}
	for _, poly := range shape.children {
		if !poly.is(tt, "Polygon") {
			continue
		}
		if len(o.Polygons) >= 16 {
			return o, ErrMalformed
		}
		var points []Point
		for _, c := range poly.children {
			if c.is(tt, "Point") {
				p, e := point(c)
				if e != nil || len(points) >= 128 {
					return o, ErrMalformed
				}
				points = append(points, *p)
			}
		}
		if len(points) < 3 {
			return o, ErrMalformed
		}
		o.Polygons = append(o.Polygons, points)
	}
	return o, nil
}
func utc(n *element) (time.Time, error) {
	s := n.attr("UtcTime")
	t, e := time.Parse(time.RFC3339Nano, s)
	if e != nil {
		t, e = time.Parse("2006-01-02T15:04:05", s)
	}
	if e != nil || t.IsZero() || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
		return time.Time{}, ErrMalformed
	}
	return t.UTC(), nil
}
func parseFrame(n *element) (Frame, error) {
	f := Frame{Source: n.attr("Source"), Objects: []Object{}}
	var e error
	f.UTC, e = utc(n)
	if e != nil || !clean(f.Source, 128) {
		return f, ErrMalformed
	}
	tr := n.child(tt, "Transformation")
	f.Translate, e = point(tr.child(tt, "Translate"))
	if e != nil {
		return f, e
	}
	f.Scale, e = point(tr.child(tt, "Scale"))
	if e != nil {
		return f, e
	}
	for _, child := range n.children {
		if child.is(tt, "Object") {
			v, e := parseObject(child)
			if e != nil || len(f.Objects) >= 256 {
				return f, ErrMalformed
			}
			f.Objects = append(f.Objects, v)
		}
	}
	return f, nil
}

func notifications(n *element, out *ONVIFScene) error {
	for _, message := range n.children {
		if !message.is(wsnt, "NotificationMessage") {
			continue
		}
		m := message.child(wsnt, "Message").child(tt, "Message")
		if m == nil {
			continue
		}
		event := Event{Topic: message.child(wsnt, "Topic").value(), Operation: m.attr("PropertyOperation")}
		when, e := utc(m)
		if e != nil || event.Topic == "" || !clean(event.Topic, 256) || !clean(event.Operation, 32) || len(out.Events) >= 128 {
			return ErrMalformed
		}
		event.UTC = when
		for key, items := range map[string]*[]Item{"Source": &event.Source, "Key": &event.Key, "Data": &event.Data} {
			section := m.child(tt, key)
			if section == nil {
				continue
			}
			for _, i := range section.children {
				if !i.is(tt, "SimpleItem") {
					continue
				}
				v := Item{i.attr("Name"), i.attr("Value")}
				if len(*items) >= 64 || v.Name == "" || !clean(v.Name, 128) || !clean(v.Value, 512) {
					return ErrMalformed
				}
				*items = append(*items, v)
			}
		}
		out.Events = append(out.Events, event)
	}
	return nil
}

// ParseMetadata decodes one complete ONVIF XML document. No classification,
// detection, interpolation or cross-device tracking occurs here.
func ParseMetadata(buf []byte, verifiedProfileM bool) (Scene, error) {
	n, e := document(buf)
	if e != nil || !n.is(tt, "MetadataStream") {
		return Scene{}, ErrMalformed
	}
	var result Scene
	out := &result.ONVIF
	frames := &out.Analytics
	if verifiedProfileM {
		frames = &out.ProfileM
	}
	for _, s := range n.children {
		switch {
		case s.is(tt, "VideoAnalytics"):
			for _, c := range s.children {
				if c.is(tt, "Frame") {
					f, e := parseFrame(c)
					if e != nil || len(*frames) >= 64 {
						return Scene{}, ErrMalformed
					}
					*frames = append(*frames, f)
				}
			}
		case s.is(tt, "Event"):
			if e := notifications(s, out); e != nil {
				return Scene{}, e
			}
		}
	}
	return result, nil
}
