package device

import (
	"context"
	"encoding/json"
	"regexp"
	"time"
)

// Hub reads one explicitly authorized entity. It never requests all states,
// enumerates devices, follows entity references or invokes hub services.
type Hub struct {
	ep     *endpoint
	entity string
}
type Entity struct {
	ID      string    `json:"entityId"`
	State   string    `json:"state"`
	Class   string    `json:"deviceClass,omitempty"`
	Unit    string    `json:"unit,omitempty"`
	Updated time.Time `json:"updated"`
}

var sensorName = regexp.MustCompile(`^(binary_sensor|sensor)\.[a-z0-9_]+$`)

func (h Hub) Status(ctx context.Context) (State, error) {
	if h.ep == nil {
		return State{}, ErrUnsupported
	}
	target, e := h.ep.service("/api/states/" + h.entity)
	if e != nil {
		return State{}, e
	}
	body, e := target.request(ctx, "GET", "", "", false, "Bearer "+h.ep.pass)
	if e != nil {
		return State{}, e
	}
	var v struct {
		ID         string `json:"entity_id"`
		State      string
		Updated    time.Time `json:"last_updated"`
		Attributes struct {
			Class string `json:"device_class"`
			Unit  string `json:"unit_of_measurement"`
		}
	}
	if json.Unmarshal(body, &v) != nil || v.ID != h.entity || v.Updated.IsZero() || !clean(v.State, 128) || v.State == "" || !clean(v.Attributes.Class, 64) || !clean(v.Attributes.Unit, 32) {
		return State{}, ErrMalformed
	}
	return State{ObservedAt: time.Now().UTC(), HomeAssistant: &Entity{v.ID, v.State, v.Attributes.Class, v.Attributes.Unit, v.Updated.UTC()}}, nil
}

func (h Hub) Subscribe(ctx context.Context, interval time.Duration, consume func(State) error) error {
	return poll(ctx, interval, h.Status, consume)
}
