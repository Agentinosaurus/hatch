package device

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentinosaurus/hatch"
)

const sensors = `{"sys":{"mac":"private"},"wifi":{"ssid":"secret"},"temperature:1":{"tC":21.4},"humidity:0":{"rh":43},"input:0":{"state":false},"switch:0":{"output":false,"apower":4.5},"light:1":{"output":true,"brightness":20},"script:0":{"code":"hidden"}}`

func TestLocalRPC(t *testing.T) {
	var written, queries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" || r.Method != "POST" {
			t.Error("wrong endpoint")
		}
		auth := r.Header.Get("Authorization")
		if auth == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="local", nonce="opaque", algorithm=SHA-256, qop="auth"`)
			w.WriteHeader(401)
			return
		}
		if !strings.HasPrefix(auth, "Digest ") || strings.Contains(auth, "password") {
			t.Error("authentication")
		}
		var req struct {
			Method string
			Params struct {
				ID int
				On *bool
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("request")
		}
		switch req.Method {
		case "Shelly.GetStatus":
			queries.Add(1)
			fmt.Fprint(w, `{"id":1,"result":`+sensors+`}`)
		case "Switch.Set", "Light.Set":
			if req.Params.On == nil || !*req.Params.On {
				t.Error("wrong setting")
			}
			written.Add(1)
			fmt.Fprint(w, `{"id":1,"result":{"was_on":false}}`)
		default:
			t.Error(req.Method)
		}
	}))
	defer srv.Close()
	opts := testOptions(srv.Listener.Addr().String())
	target := Target{Shelly: Endpoint{origin, "admin", "password"}}
	ctx := t.Context()
	c, e := Connect(ctx, target, opts)
	if e != nil {
		t.Fatal(e)
	}
	if len(c.Capabilities().Shelly) != 5 || queries.Load() != 1 || c.Shelly.Set(ctx, "switch:0", true) != ErrDenied {
		t.Fatal("read scope")
	}
	stop := errors.New("stop")
	e = c.Shelly.Subscribe(ctx, time.Second, func(s State) error {
		raw, _ := json.Marshal(s)
		out := string(raw)
		if !strings.Contains(out, `"input":false`) || !strings.Contains(out, `"celsius":21.4`) || strings.Contains(out, "secret") || strings.Contains(out, "private") || strings.Contains(out, "hidden") {
			t.Fatal("wrong fields")
		}
		return stop
	})
	if !errors.Is(e, stop) {
		t.Fatal(e)
	}
	opts.AllowSwitch = true
	c, e = Connect(ctx, target, opts)
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"script:0", "input:0", "switch:1", "switch:00", "switch:0/../"} {
		if c.Shelly.Set(ctx, k, true) == nil {
			t.Fatal("unsafe channel")
		}
	}
	if written.Load() != 0 || c.Shelly.Set(ctx, "switch:0", true) != nil || c.Shelly.Set(ctx, "light:1", true) != nil || written.Load() != 2 {
		t.Fatal("write")
	}
	if c.Shelly.Subscribe(ctx, time.Millisecond, func(State) error { return nil }) != hatch.InvalidSource {
		t.Fatal("unbounded polling")
	}
}

func TestHomeAssistant(t *testing.T) {
	calls := atomic.Int32{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/states/binary_sensor.door" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("scope")
		}
		fmt.Fprint(w, `{"entity_id":"binary_sensor.door","state":"unavailable","attributes":{"device_class":"door","friendly_name":"private"},"last_updated":"2026-03-01T10:11:12Z"}`)
	}))
	defer srv.Close()
	opts := testOptions(srv.Listener.Addr().String())
	opts.Roots = x509.NewCertPool()
	opts.Roots.AddCert(srv.Certificate())
	opts.TLSName = "example.com"
	ctx := t.Context()
	target := Target{HomeAssistant: Endpoint{URL: origin, Password: "test"}, EntityID: "binary_sensor.door"}
	if _, e := Connect(ctx, target, opts); e != hatch.Blocked {
		t.Fatal("token over plaintext")
	}
	target.HomeAssistant.URL = "https://" + host
	for _, unsafe := range []string{"lock.gate", "sensor.a?extra", "binary_sensor../", "*", ""} {
		v := target
		v.EntityID = unsafe
		if _, e := Connect(ctx, v, opts); e == nil {
			t.Fatal("unsafe entity")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected connection")
	}
	c, e := Connect(ctx, target, opts)
	if e != nil {
		t.Fatal(e)
	}
	if !c.Capabilities().HomeAssistant {
		t.Fatal("missing integration")
	}
	e = c.HomeAssistant.Subscribe(ctx, time.Second, func(s State) error {
		if s.HomeAssistant.State != "unavailable" || s.HomeAssistant.Class != "door" {
			t.Fatal("state")
		}
		return context.Canceled
	})
	if e != context.Canceled || calls.Load() != 2 {
		t.Fatal(e)
	}
}

func TestHTTPLimits(t *testing.T) {
	for _, test := range []struct {
		code int
		body string
		want error
	}{
		{401, "secret", hatch.Rejected}, {307, "secret", hatch.Redirected}, {200, strings.Repeat("x", maxDocument+1), ErrMalformed}, {200, `{"id":2,"result":{}}`, ErrMalformed},
	} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Location", origin+"/wrong")
			w.WriteHeader(test.code)
			_, _ = io.WriteString(w, test.body)
		}))
		_, e := Connect(t.Context(), Target{Shelly: Endpoint{URL: origin}}, testOptions(srv.Listener.Addr().String()))
		srv.Close()
		if calls.Load() != 1 || !errors.Is(e, test.want) {
			t.Fatal(test.code, e)
		}
	}
}
func FuzzSensorState(f *testing.F) {
	f.Add([]byte(sensors))
	f.Add([]byte("null"))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, e := parseStatus(b)
		if e == nil && len(s.Shelly) > 256 {
			t.Fatal("unbounded")
		}
	})
}
