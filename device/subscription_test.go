package device

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use an abbreviated device lease without changing the requested duration.
// The fixed camera clock is deliberately unrelated to the test host clock.
func TestPullPointRenewal(t *testing.T) {
	if testing.Short() {
		t.Skip("real-time lease")
	}
	var renewed, closed atomic.Int32
	opts := testSOAP(t, func(method, b string) string {
		switch method {
		case "GetCapabilities":
			return capabilityXML
		case "CreatePullPointSubscription":
			return `<m:SubscriptionReference><a:Address>/sub</a:Address></m:SubscriptionReference>` + strings.Replace(lease, "10:01:00", "10:00:10", 1)
		case "Renew":
			renewed.Add(1)
			return lease
		case "PullMessages":
			if renewed.Load() > 0 {
				return eventXML
			}
			time.Sleep(250 * time.Millisecond)
		case "Unsubscribe":
			closed.Add(1)
		default:
			t.Error(method)
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, e := Connect(ctx, camera, opts)
	if e != nil {
		t.Fatal(e)
	}
	e = c.ONVIF.Events.Subscribe(ctx, func(Scene) error { cancel(); return nil })
	if e != context.Canceled || renewed.Load() != 1 || closed.Load() != 1 {
		t.Fatal("renewal", e, renewed.Load(), closed.Load())
	}
}

func TestMetadataExtensions(t *testing.T) {
	b := strings.Replace(metaXML, "<tt:Appearance>", `<tt:Appearance><tt:Transformation><tt:Translate x="2" y="3"/></tt:Transformation>`, 1)
	b = strings.Replace(b, "</tt:Shape>", `<tt:Polygon><tt:Point x="3" y="5"/><tt:Point x="2" y="2"/><tt:Point x="4" y="0"/></tt:Polygon></tt:Shape>`, 1)
	b = strings.Replace(b, "</tt:Class>", `<tt:ClassCandidate><tt:Type>Other</tt:Type><tt:Likelihood>0.15</tt:Likelihood></tt:ClassCandidate></tt:Class>`, 1)
	scene, e := ParseMetadata([]byte(b), false)
	if e != nil {
		t.Fatal(e)
	}
	o := scene.ONVIF.Analytics[0].Objects[0]
	if len(o.Polygons) != 2 || o.Translate.Y != 3 || len(o.Classes) != 3 || *o.Classes[2].Likelihood != 0.15 {
		t.Fatal("missing native claims")
	}
	for _, bad := range []string{`<a:To xmlns:a="` + addressNS + `">elsewhere</a:To>`, `<x:Id xmlns:x="urn:vendor"><x:Header/></x:Id>`} {
		doc, e := document([]byte("<params>" + bad + "</params>"))
		if e != nil {
			t.Fatal(e)
		}
		if _, e := parameters(doc); e == nil {
			t.Fatal("unexpected header")
		}
	}
}
