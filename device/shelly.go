package device

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentinosaurus/hatch"
)

// Shelly reads Gen2+ local RPC. Never copy full GetStatus responses into
// application reports. They can contain network names and identifiers.
type Shelly struct {
	ep    *endpoint
	write bool
	known []string
}
type State struct {
	ObservedAt    time.Time `json:"observedAt"`
	Shelly        []Reading `json:"shelly,omitempty"`
	HomeAssistant *Entity   `json:"homeAssistant,omitempty"`
}
type Reading struct {
	Component  string   `json:"component"`
	Celsius    *float64 `json:"celsius,omitempty"`
	Humidity   *float64 `json:"humidity,omitempty"`
	Watts      *float64 `json:"watts,omitempty"`
	Volts      *float64 `json:"volts,omitempty"`
	Lux        *float64 `json:"lux,omitempty"`
	Input      *bool    `json:"input,omitempty"`
	Output     *bool    `json:"output,omitempty"`
	Brightness *float64 `json:"brightness,omitempty"`
}

func (s Shelly) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if s.ep == nil {
		return nil, ErrUnsupported
	}
	target, e := s.ep.service("/rpc")
	if e != nil {
		return nil, e
	}
	req, e := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if e != nil {
		return nil, ErrMalformed
	}
	b, e := target.post(ctx, "application/json", string(req), true)
	if e != nil {
		return nil, e
	}
	var res struct {
		ID     int
		Method json.RawMessage
		Params json.RawMessage
		Result json.RawMessage
		Error  *struct{ Code int }
	}
	if json.Unmarshal(b, &res) != nil || res.ID != 1 || len(res.Method) != 0 {
		return nil, ErrMalformed
	}
	if res.Error != nil {
		if res.Error.Code == 401 || res.Error.Code == 403 {
			return nil, hatch.Rejected
		}
		return nil, ErrUnsupported
	}
	// Light.Set has no return value. The manufacturer's HTTP RPC example
	// puts the explicit null in params instead of result. An absent reply,
	// a mismatched id or a null for a different method is not an ACK.
	if method == "Light.Set" && (len(res.Params) == 0 && string(res.Result) == "null" ||
		len(res.Result) == 0 && string(res.Params) == "null") {
		return nil, nil
	}
	if len(res.Params) != 0 || len(res.Result) == 0 || res.Result[0] != '{' {
		return nil, ErrMalformed
	}
	return res.Result, nil
}
func (s Shelly) Status(ctx context.Context) (State, error) {
	b, e := s.rpc(ctx, "Shelly.GetStatus", struct{}{})
	if e != nil {
		return State{}, e
	}
	return parseStatus(b)
}
func component(key string) (string, int, bool) {
	name, str, ok := strings.Cut(key, ":")
	id, e := strconv.ParseUint(str, 10, 16)
	return name, int(id), ok && e == nil && strconv.Itoa(int(id)) == str
}
func parseStatus(b []byte) (State, error) {
	var parts map[string]json.RawMessage
	if len(b) > maxDocument || json.Unmarshal(b, &parts) != nil || parts == nil || len(parts) > 256 {
		return State{}, ErrMalformed
	}
	state := State{ObservedAt: time.Now().UTC()}
	for key, raw := range parts {
		kind, _, ok := component(key)
		if !ok {
			continue
		}
		switch kind {
		case "temperature", "humidity", "illuminance", "input", "switch", "light", "pm1":
		default:
			continue
		}
		var v struct {
			TC, RH, APower, Voltage, Lux, Brightness *float64
			State, Output                            *bool
		}
		if json.Unmarshal(raw, &v) != nil || string(raw) == "null" {
			return State{}, ErrMalformed
		}
		r := Reading{Component: key}
		switch kind {
		case "temperature":
			r.Celsius = v.TC
		case "humidity":
			r.Humidity = v.RH
		case "illuminance":
			r.Lux = v.Lux
		case "input":
			r.Input = v.State
		case "light":
			r.Output = v.Output
			r.Brightness = v.Brightness
		case "switch", "pm1":
			r.Watts = v.APower
			r.Volts = v.Voltage
			if kind == "switch" {
				r.Output = v.Output
			}
		}
		state.Shelly = append(state.Shelly, r)
	}
	slices.SortFunc(state.Shelly, func(a, b Reading) int { return strings.Compare(a.Component, b.Component) })
	return state, nil
}

// Set only accepts a channel listed at Connect. No generic RPC, toggles,
// scripts, firmware, access control, or configuration operations.
func (s Shelly) Set(ctx context.Context, key string, on bool) error {
	if !s.write {
		return ErrDenied
	}
	kind, id, ok := component(key)
	if !ok || !slices.Contains(s.known, key) {
		return ErrUnsupported
	}
	var method string
	switch kind {
	case "switch":
		method = "Switch.Set"
	case "light":
		method = "Light.Set"
	default:
		return ErrUnsupported
	}
	result, e := s.rpc(ctx, method, map[string]any{"id": id, "on": on})
	if e != nil {
		return e
	}
	if kind == "light" && result == nil {
		return nil
	}
	var reply struct {
		WasOn *bool `json:"was_on"`
	}
	if json.Unmarshal(result, &reply) != nil || reply.WasOn == nil {
		return ErrMalformed
	}
	return nil
}
func (s Shelly) Subscribe(ctx context.Context, interval time.Duration, consume func(State) error) error {
	return poll(ctx, interval, s.Status, consume)
}

func poll(ctx context.Context, interval time.Duration, status func(context.Context) (State, error), consume func(State) error) error {
	if interval < time.Second || interval > time.Hour || consume == nil {
		return hatch.InvalidSource
	}
	for ctx.Err() == nil {
		state, e := status(ctx)
		if e != nil {
			return e
		}
		if e = consume(state); e != nil {
			return e
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return ctx.Err()
}
