package device

import (
	"context"
	"crypto/rand"
	"crypto/sha1" // Required by the ONVIF UsernameToken PasswordDigest wire format.
	"encoding/base64"
	"fmt"
	"time"

	"github.com/agentinosaurus/hatch"
)

const (
	soapNS    = "http://www.w3.org/2003/05/soap-envelope"
	deviceNS  = "http://www.onvif.org/ver10/device/wsdl"
	ptzNS     = "http://www.onvif.org/ver20/ptz/wsdl"
	eventNS   = "http://www.onvif.org/ver10/events/wsdl"
	addressNS = "http://www.w3.org/2005/08/addressing"
)

func (ep *endpoint) security() string {
	if ep.user == "" {
		return ""
	}
	nonce := make([]byte, 20)
	rand.Read(nonce)
	created := time.Now().UTC().Format(time.RFC3339)
	h := sha1.New()
	h.Write(nonce)
	h.Write([]byte(created))
	h.Write([]byte(ep.pass))
	enc := base64.StdEncoding.EncodeToString
	return `<wsse:Security xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd" xmlns:wsu="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"><wsse:UsernameToken><wsse:Username>` + escaped(ep.user) + `</wsse:Username><wsse:Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">` + enc(h.Sum(nil)) + `</wsse:Password><wsse:Nonce EncodingType="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary">` + enc(nonce) + `</wsse:Nonce><wsu:Created>` + created + `</wsu:Created></wsse:UsernameToken></wsse:Security>`
}

func (ep *endpoint) soap(ctx context.Context, ns, action, method, args, refs string) (*element, error) {
	id := make([]byte, 16)
	rand.Read(id)
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	msgID := fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	body := `<s:Envelope xmlns:s="` + soapNS + `" xmlns:a="` + addressNS + `" xmlns:tt="` + tt + `" xmlns:m="` + ns + `"><s:Header><a:Action>` + action + `</a:Action><a:MessageID>` + msgID + `</a:MessageID><a:ReplyTo><a:Address>` + addressNS + `/anonymous</a:Address></a:ReplyTo><a:To>` + escaped(ep.u.String()) + `</a:To>` + refs + ep.security() + `</s:Header><s:Body><m:` + method + `>` + args + `</m:` + method + `></s:Body></s:Envelope>`
	data, e := ep.post(ctx, `application/soap+xml; charset=utf-8; action="`+action+`"`, body, false)
	if e != nil {
		return nil, e
	}
	root, e := document(data)
	if e != nil || !root.is(soapNS, "Envelope") {
		return nil, ErrMalformed
	}
	b := root.child(soapNS, "Body")
	if b.child(soapNS, "Fault") != nil {
		return nil, ErrUnsupported
	}
	if b == nil || len(b.children) != 1 || !b.children[0].is(ns, method+"Response") {
		return nil, ErrMalformed
	}
	return b.children[0], nil
}

func (c *Client) inspectONVIF(ctx context.Context, ep *endpoint, opts Options) error {
	r, e := ep.soap(ctx, deviceNS, deviceNS+"/GetCapabilities", "GetCapabilities", "<m:Category>All</m:Category>", "")
	if e != nil {
		return e
	}
	caps := r.child(deviceNS, "Capabilities")
	if caps == nil {
		return ErrMalformed
	}
	for _, name := range []string{"Events", "PTZ"} {
		svc := caps.child(tt, name)
		if svc == nil {
			continue
		}
		addr := svc.child(tt, "XAddr").value()
		if addr == "" {
			continue
		}
		target, e := ep.service(addr)
		if e != nil {
			return e
		}
		if name == "PTZ" {
			c.caps.ONVIF.PTZ = true
			c.ONVIF.PTZ = PTZ{target, opts.AllowPTZ}
		} else if v := svc.child(tt, "WSPullPointSupport").value(); v == "true" || v == "1" {
			c.caps.ONVIF.Events = true
			c.ONVIF.Events = Events{target}
		}
	}
	return nil
}

type PTZ struct {
	ep    *endpoint
	write bool
}
type Position struct {
	PanTilt      *Point   `json:"panTilt,omitempty"`
	PanTiltSpace string   `json:"panTiltSpace,omitempty"`
	Zoom         *float64 `json:"zoom,omitempty"`
	ZoomSpace    string   `json:"zoomSpace,omitempty"`
}
type Preset struct {
	Token    string   `json:"token"`
	Name     string   `json:"name,omitempty"`
	Position Position `json:"position"`
}

func coordinates(n *element) (Position, error) {
	var p Position
	if xy := n.child(tt, "PanTilt"); xy != nil {
		v, e := point(xy)
		if e != nil {
			return p, e
		}
		p.PanTilt = v
		p.PanTiltSpace = xy.attr("space")
	}
	if z := n.child(tt, "Zoom"); z != nil {
		v, e := number(z.attr("x"))
		if e != nil {
			return p, e
		}
		p.Zoom = &v
		p.ZoomSpace = z.attr("space")
	}
	if !clean(p.PanTiltSpace, 256) || !clean(p.ZoomSpace, 256) {
		return Position{}, ErrMalformed
	}
	return p, nil
}
func (p PTZ) call(ctx context.Context, profile, method, args string, write bool) (*element, error) {
	if p.ep == nil {
		return nil, ErrUnsupported
	}
	if write && !p.write {
		return nil, ErrDenied
	}
	if profile == "" || !clean(profile, 128) {
		return nil, hatch.InvalidSource
	}
	return p.ep.soap(ctx, ptzNS, ptzNS+"/"+method, method, "<m:ProfileToken>"+escaped(profile)+"</m:ProfileToken>"+args, "")
}
func (p PTZ) Position(ctx context.Context, profile string) (Position, error) {
	r, e := p.call(ctx, profile, "GetStatus", "", false)
	if e != nil {
		return Position{}, e
	}
	v, e := coordinates(r.child(ptzNS, "PTZStatus").child(tt, "Position"))
	if e == nil && v.PanTilt == nil && v.Zoom == nil {
		return Position{}, ErrUnsupported
	}
	return v, e
}
func (p PTZ) Presets(ctx context.Context, profile string) ([]Preset, error) {
	r, e := p.call(ctx, profile, "GetPresets", "", false)
	if e != nil {
		return nil, e
	}
	out := []Preset{}
	for _, n := range r.children {
		if !n.is(ptzNS, "Preset") {
			continue
		}
		v, e := coordinates(n.child(tt, "PTZPosition"))
		t, name := n.attr("token"), n.child(tt, "Name").value()
		if e != nil || t == "" || !clean(t, 128) || !clean(name, 128) || len(out) >= 256 {
			return nil, ErrMalformed
		}
		out = append(out, Preset{t, name, v})
	}
	return out, nil
}
func (p PTZ) GotoPreset(ctx context.Context, profile, token string) error {
	if !p.write {
		return ErrDenied
	}
	if token == "" || !clean(token, 128) {
		return hatch.InvalidSource
	}
	presets, e := p.Presets(ctx, profile)
	if e != nil {
		return e
	}
	for _, v := range presets {
		if v.Token == token {
			_, e = p.call(ctx, profile, "GotoPreset", "<m:PresetToken>"+escaped(token)+"</m:PresetToken>", true)
			return e
		}
	}
	return ErrUnsupported
}

// Nudge requests one small relative movement in the standard generic space.
// Never issues continuous movement, even if a camera rejects relative motion.
func (p PTZ) Nudge(ctx context.Context, profile string, x, y, zoom float64) error {
	for _, v := range []float64{x, y, zoom} {
		if !(v >= -0.25 && v <= 0.25) {
			return hatch.InvalidSource
		}
	}
	if x == 0 && y == 0 && zoom == 0 {
		return hatch.InvalidSource
	}
	args := "<m:Translation>"
	if x != 0 || y != 0 {
		args += fmt.Sprintf(`<tt:PanTilt x="%.6f" y="%.6f" space="http://www.onvif.org/ver10/tptz/PanTiltSpaces/TranslationGenericSpace"/>`, x, y)
	}
	if zoom != 0 {
		args += fmt.Sprintf(`<tt:Zoom x="%.6f" space="http://www.onvif.org/ver10/tptz/ZoomSpaces/TranslationGenericSpace"/>`, zoom)
	}
	_, e := p.call(ctx, profile, "RelativeMove", args+"</m:Translation>", true)
	return e
}
func (p PTZ) Stop(ctx context.Context, profile string) error {
	_, e := p.call(ctx, profile, "Stop", "<m:PanTilt>true</m:PanTilt><m:Zoom>true</m:Zoom>", true)
	return e
}
