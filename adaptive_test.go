package hatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentinosaurus/hatch/media"
)

func TestAdaptivePlan(t *testing.T) {
	ps := testProfiles()
	ps[3].Encoder.Resolution.Width, ps[3].Encoder.Resolution.Height = 640, 360
	for mode, want := range map[Mode]string{Eco: "low", Balanced: "data"} {
		plan, err := AdaptivePlan(t.Context(), ps, mode)
		if err != nil || plan.ProfileToken() != want || plan.DetailToken() != "base" || plan.Reason != "adaptive" {
			t.Fatal(plan, err)
		}
		b, _ := json.Marshal(plan)
		if strings.Contains(string(b)+fmt.Sprint(plan), "base") || strings.Contains(string(b), want) {
			t.Fatal("tokens escaped")
		}
		calls := 0
		back, _, err := plan.Verify(t.Context(), func(_ context.Context, p Plan) (media.Report, error) {
			calls++
			if calls == 1 {
				return media.Report{}, NoVideo
			}
			return media.Report{Tracks: []media.Track{{Kind: "video", Evidence: media.Decoded}}}, nil
		})
		if err != nil || calls != 2 || back.DetailToken() != "" || back.ProfileToken() != "base" {
			t.Fatal("fallback", back, err)
		}
	}
	for _, change := range []func(*StreamProfile){
		func(p *StreamProfile) { p.Source.Token = "other" },
		func(p *StreamProfile) { p.Source.Bounds.X++ },
		func(p *StreamProfile) { p.Encoder.Encoding = "H265" },
		func(p *StreamProfile) { p.Encoder.Resolution.Width = 960 },
		func(p *StreamProfile) { p.Encoder.Resolution.Width = 1282 },
		func(p *StreamProfile) { p.Encoder.Rate.FPS = 1 },
		func(p *StreamProfile) { p.Encoder.Rate.Bitrate = 5000 },
		func(p *StreamProfile) { p.Encoder.Rate.FPS = 180 },
	} {
		q := ps[4]
		change(&q)
		p, err := AdaptivePlan(t.Context(), []StreamProfile{ps[0], q}, Eco)
		if err != nil || p.Alternative() || p.DetailToken() != "" {
			t.Fatal("unsafe alternative", p)
		}
	}
	if _, err := AdaptivePlan(t.Context(), ps, Original); err != InvalidSource {
		t.Fatal(err)
	}
	if _, err := AdaptivePlan(t.Context(), append(ps, ps[0]), Eco); err != NoProfile {
		t.Fatal(err)
	}
}

func TestStreamPoolSharing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var starts, open atomic.Int32
		p := NewStreamPool(t.Context(), "base", PoolOptions{}, func(ctx context.Context, publish func(string)) error {
			starts.Add(1)
			if open.Add(1) != 1 {
				t.Error("overlapping opens")
			}
			defer open.Add(-1)
			time.Sleep(time.Second)
			publish("hd")
			publish("duplicate")
			<-ctx.Done()
			time.Sleep(time.Second)
			return ctx.Err()
		})
		defer p.Close()
		p.Warm()
		if v, hd := p.Current(); hd || v != "base" {
			t.Fatal(v, hd)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if v, hd, done := p.Acquire(ctx); hd || v != "base" {
			t.Fatal(v)
		} else {
			done()
		}
		var wg sync.WaitGroup
		for range 64 {
			wg.Go(func() {
				v, hd, done := p.Acquire(t.Context())
				if !hd || v != "hd" {
					t.Error(v)
				}
				done()
				done()
			})
		}
		wg.Wait()
		_, _, release := p.Acquire(t.Context())
		time.Sleep(time.Minute)
		if open.Load() != 1 || starts.Load() != 1 {
			t.Fatal("lost lease")
		}
		release()
		time.Sleep(19 * time.Second)
		p.Warm()
		time.Sleep(19 * time.Second)
		if _, hd := p.Current(); !hd {
			t.Fatal("early idle")
		}
		time.Sleep(1500 * time.Millisecond)
		p.Warm()
		if _, hd := p.Current(); hd {
			t.Fatal("reused closing stream")
		}
		time.Sleep(time.Second)
		if open.Load() != 0 || starts.Load() != 1 {
			t.Fatal("cleanup")
		}
		p.Warm()
		synctest.Wait()
		p.Close()
		p.Warm()
		if open.Load() != 0 || starts.Load() != 2 {
			t.Fatal("shutdown")
		}
	})
}

func TestStreamPoolFailure(t *testing.T) {
	for _, issue := range []error{TimedOut, Unavailable, Rejected, Blocked, ChangedCertificate, errors.New("opaque")} {
		synctest.Test(t, func(t *testing.T) {
			calls := 0
			p := NewStreamPool(t.Context(), 1, PoolOptions{}, func(context.Context, func(int)) error { calls++; return issue })
			defer p.Close()
			for range 2 {
				if v, detail, done := p.Acquire(t.Context()); v != 1 || detail {
					t.Fatal("failed fallback")
				} else {
					done()
				}
			}
			time.Sleep(61 * time.Second)
			p.Warm()
			synctest.Wait()
			want := 1
			if issue == TimedOut || issue == Unavailable {
				want = 2
			}
			if calls != want {
				t.Fatal(issue, calls)
			}
		})
	}
}

func BenchmarkAdaptivePlan(b *testing.B) {
	ps := testProfiles()
	for b.Loop() {
		_, _ = AdaptivePlan(b.Context(), ps, Balanced)
	}
}

func BenchmarkStreamPool(b *testing.B) {
	p := NewStreamPool(b.Context(), 1, PoolOptions{}, func(ctx context.Context, ready func(int)) error { ready(2); <-ctx.Done(); return nil })
	defer p.Close()
	_, _, release := p.Acquire(b.Context())
	defer release()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			p.Warm()
			p.Current()
		}
	})
}
