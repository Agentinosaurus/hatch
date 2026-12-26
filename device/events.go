package device

import (
	"context"
	"regexp"
	"time"

	"github.com/agentinosaurus/hatch"
)

type Events struct{ ep *endpoint }

const manager = "http://docs.oasis-open.org/wsn/bw-2/SubscriptionManager/"

var xmlName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]{0,63}$`)

// Permit simple subscription identifiers only. Never copy untrusted XML,
// SOAP headers, WS-Addressing instructions or credentials into a request.
func parameters(n *element) (string, error) {
	if n == nil {
		return "", nil
	}
	out := ""
	for _, v := range n.children {
		ns := v.Name.Space
		if len(n.children) > 4 || len(v.children) != 0 || !xmlName.MatchString(v.Name.Local) || ns == "" || ns == addressNS || ns == soapNS || !clean(ns, 256) || !clean(v.value(), 256) {
			return "", ErrMalformed
		}
		switch v.Name.Local {
		case "SubscriptionId", "SubscriptionID", "SubscriptionIdentifier", "Identifier", "SubscriptionReference", "Id", "ID":
		default:
			return "", ErrUnsupported
		}
		out += `<ref:` + v.Name.Local + ` xmlns:ref="` + escaped(ns) + `" a:IsReferenceParameter="true">` + escaped(v.value()) + `</ref:` + v.Name.Local + `>`
	}
	return out, nil
}
func renewIn(r *element, ns string) (time.Duration, error) {
	start, e := time.Parse(time.RFC3339Nano, r.child(ns, "CurrentTime").value())
	if e != nil {
		return 0, ErrMalformed
	}
	expiry, e := time.Parse(time.RFC3339Nano, r.child(ns, "TerminationTime").value())
	if e != nil || expiry.Sub(start) < 10*time.Second {
		return 0, ErrMalformed
	}
	return min(expiry.Sub(start)/2, 30*time.Second), nil
}

// Subscribe creates one PullPoint, renews its finite lease and attempts a
// bounded unsubscribe even after caller cancellation. Return an error from
// consume to stop. Consumers must finish promptly.
func (ev Events) Subscribe(ctx context.Context, consume func(Scene) error) error {
	if ev.ep == nil {
		return ErrUnsupported
	}
	if consume == nil {
		return hatch.InvalidSource
	}
	created, e := ev.ep.soap(ctx, eventNS, eventNS+"/EventPortType/CreatePullPointSubscriptionRequest", "CreatePullPointSubscription", "<m:InitialTerminationTime>PT60S</m:InitialTerminationTime>", "")
	if e != nil {
		return e
	}
	ref := created.child(eventNS, "SubscriptionReference")
	sub, e := ev.ep.service(ref.child(addressNS, "Address").value())
	if e != nil {
		return e
	}
	refs, e := parameters(ref.child(addressNS, "ReferenceParameters"))
	if e != nil {
		return e
	}
	defer func() {
		end, stop := context.WithTimeout(context.WithoutCancel(ctx), 1500*time.Millisecond)
		defer stop()
		_, _ = sub.soap(end, wsnt, manager+"UnsubscribeRequest", "Unsubscribe", "", refs)
	}()
	delay, e := renewIn(created, wsnt)
	if e != nil {
		return e
	}
	renew := time.Now().Add(delay)
	for ctx.Err() == nil {
		if !time.Now().Before(renew) {
			r, e := sub.soap(ctx, wsnt, manager+"RenewRequest", "Renew", "<m:TerminationTime>PT60S</m:TerminationTime>", refs)
			if e != nil {
				return e
			}
			delay, e = renewIn(r, wsnt)
			if e != nil {
				return e
			}
			renew = time.Now().Add(delay)
		}
		start := time.Now()
		r, e := sub.soap(ctx, eventNS, eventNS+"/PullPointSubscription/PullMessagesRequest", "PullMessages", "<m:Timeout>PT3S</m:Timeout><m:MessageLimit>32</m:MessageLimit>", refs)
		if e != nil {
			return e
		}
		var scene Scene
		if e := notifications(r, &scene.ONVIF); e != nil {
			return e
		}
		if len(scene.ONVIF.Events) > 0 && ctx.Err() == nil {
			if e := consume(scene); e != nil {
				return e
			}
		}
		// Some devices return empty responses immediately.
		if d := 100*time.Millisecond - time.Since(start); d > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
	}
	return ctx.Err()
}
