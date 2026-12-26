package hatch

import (
	"context"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"
)

func TestDiscoveryIoTOptIn(t *testing.T) {
	if len(newQuery(MDNS, true, false).packets) != 2 {
		t.Fatal("default changed")
	}
	q := newQuery(MDNS, true, true)
	if len(q.packets) != 4 {
		t.Fatal("additional questions")
	}
	addr := netip.AddrPortFrom(peer, 5353)
	for i, k := range []Kind{ShellyRPC, HomeAssistant} {
		pkt := q.packets[i+2]
		name := "_" + string(k) + "._tcp.local."
		hits, _ := q.parse(addr, dnsServiceResponse(pkt, peer, true, name))
		if len(hits) != 1 || hits[0].service.Kind != k {
			t.Fatal(hits)
		}
		var o observations
		o.add(hits[0])
		p := o.profile()
		if p.Class != IoTDevice || p.Has(Stream) || p.Has(Setup) || p.CanPrefill() {
			t.Fatal(p)
		}
		if wrong, _ := q.parse(addr, dnsServiceResponse(pkt, peer.Next(), true, name)); len(wrong) != 0 {
			t.Fatal("foreign endpoint")
		}
		if wrong, _ := q.parse(addr, dnsResponse(pkt, peer, true)); len(wrong) != 0 {
			t.Fatal("service mismatch")
		}
	}
}
func TestBusyRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		pool := NewStreamPool(t.Context(), 1, PoolOptions{}, func(ctx context.Context, publish func(int)) error {
			calls++
			if calls == 1 {
				return ErrBusy
			}
			publish(2)
			<-ctx.Done()
			return ctx.Err()
		})
		defer pool.Close()
		pool.Warm()
		synctest.Wait()
		pool.Warm()
		synctest.Wait()
		if calls != 1 {
			t.Fatal("immediate busy loop")
		}
		time.Sleep(time.Second)
		v, detail, release := pool.Acquire(t.Context())
		defer release()
		if v != 2 || !detail || calls != 2 {
			t.Fatal("capacity wasn't reconsidered")
		}
	})
}
