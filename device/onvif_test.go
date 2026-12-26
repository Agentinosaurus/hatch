package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentinosaurus/hatch"
)

const host = "192.168.42.23"
const origin = "http://" + host
const eventXML = `<w:NotificationMessage xmlns:w="` + wsnt + `"><w:Topic>tns1:RuleEngine/CellMotionDetector/Motion</w:Topic><w:Message><tt:Message UtcTime="2026-01-03T11:12:13Z" PropertyOperation="Changed"><tt:Source><tt:SimpleItem Name="VideoSource" Value="1"/></tt:Source><tt:Data><tt:SimpleItem Name="IsMotion" Value="true"/></tt:Data></tt:Message></w:Message></w:NotificationMessage>`
const metaXML = `<tt:MetadataStream xmlns:tt="` + tt + `">
<tt:VideoAnalytics><tt:Frame UtcTime="2026-01-03T11:12:13.12" Source="engine">
<tt:Transformation><tt:Translate x="-1" y="1"/><tt:Scale x="0.01" y="-0.02"/></tt:Transformation>
<tt:Object ObjectId="2"><tt:Appearance><tt:Shape><tt:BoundingBox left="22" top="4" right="50" bottom="11"/><tt:CenterOfGravity x="32" y="8"/><tt:Polygon><tt:Point x="1" y="2"/><tt:Point x="3" y="2"/><tt:Point x="2" y="3"/></tt:Polygon></tt:Shape><tt:Class><tt:Type Likelihood="0.8">Vehicle</tt:Type><tt:Type>Car</tt:Type></tt:Class></tt:Appearance></tt:Object>
</tt:Frame></tt:VideoAnalytics><tt:Event>` + eventXML + `</tt:Event></tt:MetadataStream>`

func TestNativeMetadata(t *testing.T) {
	for _, verified := range []bool{false, true} {
		s, e := ParseMetadata([]byte(metaXML), verified)
		if e != nil {
			t.Fatal(e)
		}
		o := s.ONVIF
		if len(o.Events) != 1 || o.Events[0].Data[0].Value != "true" || o.Events[0].Source[0].Name != "VideoSource" {
			t.Fatal(o)
		}
		if verified != (len(o.ProfileM) == 1) || verified == (len(o.Analytics) == 1) {
			t.Fatal("provenance")
		}
		f := append(o.Analytics, o.ProfileM...)[0]
		v := f.Objects[0]
		if f.UTC.Nanosecond() != 120000000 || f.Scale.Y != -.02 || f.Translate.X != -1 || v.Box.Left != 22 || v.Center.Y != 8 || len(v.Polygons) != 1 || len(v.Polygons[0]) != 3 || v.ID != "2" || *v.Classes[0].Likelihood != .8 || v.Classes[1].Likelihood != nil {
			t.Fatal(f)
		}
	}
	for _, bad := range []string{"", metaXML + metaXML, strings.Repeat("<a>", 35), strings.Repeat("x", maxDocument+1), "<!DOCTYPE x>" + metaXML, strings.ReplaceAll(metaXML, tt, "other"), strings.Replace(metaXML, "0.8", "NaN", 1), strings.Replace(metaXML, "0.8", "1.2", 1), strings.Replace(metaXML, "2026", "?", 1)} {
		if _, e := ParseMetadata([]byte(bad), true); e != ErrMalformed {
			t.Fatal("invalid xml accepted")
		}
	}
}

func FuzzMetadata(f *testing.F) {
	f.Add([]byte(metaXML))
	f.Add([]byte("<a/>"))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, e := ParseMetadata(b, false)
		if e == nil {
			if len(s.ONVIF.ProfileM) > 0 {
				t.Fatal("unverified")
			}
			if _, e := json.Marshal(s); e != nil {
				t.Fatal(e)
			}
		}
	})
}

func testOptions(addr string) Options {
	return Options{AllowPlaintext: true, DialContext: func(ctx context.Context, network, dest string) (net.Conn, error) {
		h, _, e := net.SplitHostPort(dest)
		if e != nil || h != host {
			return nil, hatch.Blocked
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
}
func testSOAP(t *testing.T, reply func(string, string) string) Options {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		if strings.Contains(body, "private-credential") || !strings.Contains(body, "PasswordDigest") || r.Method != "POST" {
			t.Error("credential handling")
		}
		doc, e := document(b)
		if e != nil {
			t.Error(e)
			return
		}
		op := doc.child(soapNS, "Body").children[0]
		if !strings.Contains(r.Header.Get("Content-Type"), op.Name.Local) {
			t.Error("action")
		}
		inner := reply(op.Name.Local, body)
		fmt.Fprintf(w, `<s:Envelope xmlns:s="%s" xmlns:tt="%s" xmlns:w="%s" xmlns:a="%s" xmlns:m="%s"><s:Body><m:%sResponse>%s</m:%sResponse></s:Body></s:Envelope>`, soapNS, tt, wsnt, addressNS, op.Name.Space, op.Name.Local, inner, op.Name.Local)
	}))
	t.Cleanup(srv.Close)
	return testOptions(srv.Listener.Addr().String())
}

var camera = Target{ONVIF: Endpoint{origin + "/onvif/device_service", "observer", "private-credential"}}

const capabilityXML = `<m:Capabilities><tt:PTZ><tt:XAddr>` + origin + `/ptz</tt:XAddr></tt:PTZ><tt:Events><tt:XAddr>/events</tt:XAddr><tt:WSPullPointSupport>true</tt:WSPullPointSupport></tt:Events></m:Capabilities>`
const lease = `<w:CurrentTime>2026-01-01T10:00:00Z</w:CurrentTime><w:TerminationTime>2026-01-01T10:01:00Z</w:TerminationTime>`

func TestNativeServices(t *testing.T) {
	var writes, cleanup atomic.Int32
	opts := testSOAP(t, func(method, b string) string {
		switch method {
		case "GetCapabilities":
			return capabilityXML
		case "GetStatus":
			return `<m:PTZStatus><tt:Position><tt:PanTilt x="-0.2" y="0.5"/><tt:Zoom x="0.75"/></tt:Position></m:PTZStatus>`
		case "GetPresets":
			return `<m:Preset token="a&amp;b"><tt:Name>Desk</tt:Name></m:Preset>`
		case "GotoPreset", "RelativeMove", "Stop":
			writes.Add(1)
		case "CreatePullPointSubscription":
			return `<m:SubscriptionReference><a:Address>/sub?id=1</a:Address><a:ReferenceParameters><w:SubscriptionId>42</w:SubscriptionId></a:ReferenceParameters></m:SubscriptionReference>` + lease
		case "PullMessages", "Unsubscribe":
			if !strings.Contains(b, "/sub?id=1") || !strings.Contains(b, ">42</ref:SubscriptionId>") {
				t.Error("lost reference")
			}
			if method == "Unsubscribe" {
				cleanup.Add(1)
				return ""
			}
			return eventXML
		default:
			t.Error(method)
		}
		return ""
	})
	ctx := t.Context()
	c, e := Connect(ctx, camera, opts)
	if e != nil {
		t.Fatal(e)
	}
	if !c.Capabilities().ONVIF.PTZ || !c.Capabilities().ONVIF.Events || c.Capabilities().ONVIF.ProfileM {
		t.Fatal("capabilities")
	}
	p := c.ONVIF.PTZ
	pos, e := p.Position(ctx, "video")
	if e != nil || pos.PanTilt.X != -.2 || *pos.Zoom != .75 {
		t.Fatal(e)
	}
	if p.Nudge(ctx, "video", .1, 0, 0) != ErrDenied || p.GotoPreset(ctx, "video", "a&b") != ErrDenied || p.Stop(ctx, "video") != ErrDenied || writes.Load() != 0 {
		t.Fatal("unapproved write")
	}
	opts.AllowPTZ = true
	c, e = Connect(ctx, camera, opts)
	if e != nil {
		t.Fatal(e)
	}
	p = c.ONVIF.PTZ
	if p.Nudge(ctx, "v", math.NaN(), 0, 0) == nil || p.Nudge(ctx, "v", 1, 0, 0) == nil || p.GotoPreset(ctx, "v", "absent") == nil {
		t.Fatal("bounds")
	}
	if p.Nudge(ctx, "v", .1, 0, -.2) != nil || p.GotoPreset(ctx, "video", "a&b") != nil || p.Stop(ctx, "video") != nil || writes.Load() != 3 {
		t.Fatal("control failed")
	}
	stream, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	e = c.ONVIF.Events.Subscribe(stream, func(s Scene) error {
		if len(s.ONVIF.Events) != 1 {
			t.Fatal("event")
		}
		cancel()
		return nil
	})
	if !errors.Is(e, context.Canceled) || cleanup.Load() != 1 {
		t.Fatal("subscription lifecycle", e, cleanup.Load())
	}
}

func TestOriginAndGrant(t *testing.T) {
	calls := 0
	opts := Options{DialContext: func(context.Context, string, string) (net.Conn, error) { calls++; return nil, hatch.Blocked }}
	for _, ep := range []string{origin, "https://127.0.0.1", "https://[::1]", "https://example.invalid", "https://192.168.1.1:0", "https://8.8.8.8", "https://169.254.1.2", "https://name@" + host, "https://" + host + "/%0a", "https://" + host + "#s"} {
		if _, e := Connect(t.Context(), Target{ONVIF: Endpoint{URL: ep}}, opts); e == nil {
			t.Fatal("forbidden target")
		}
	}
	if calls != 0 {
		t.Fatal("contacted forbidden endpoint")
	}
	for _, bad := range []string{"http://192.168.42.24/other", origin + ":81/ptz", "https://" + host + "/ptz", "//elsewhere.invalid/api"} {
		opts = testSOAP(t, func(string, string) string { return strings.Replace(capabilityXML, origin+"/ptz", bad, 1) })
		if _, e := Connect(t.Context(), camera, opts); e != hatch.Blocked {
			t.Fatal("cross-origin service", e)
		}
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", camera, camera), "private-credential") {
		t.Fatal("secret in diagnostics")
	}
}
