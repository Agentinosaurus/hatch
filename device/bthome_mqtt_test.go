package device

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestBTHomeKnownFrames(t *testing.T) {
	a, e := DecodeBTHome([]byte{0x40, 0, 254, 1, 69, 2, 0x06, 0xff, 3, 0x88, 0x13, 0x21, 1, 0x3a, 2})
	if e != nil || *a.PacketID != 254 || len(a.Values) != 5 || a.Values[1].Value != -2.5 || a.Values[2].Value != 50 || a.Values[3].Kind != "motion" || a.Values[4].Value != 2 {
		t.Fatal(a, e)
	}
	for _, pkt := range [][]byte{{0x41, 0x21, 1}, {0x20, 0x21, 1}, {0x40, 0, 1}, {0x40, 0x11, 2}, {0x40, 3, 2}, {0x40, 1, 101}, {0x40, 0x11, 1, 0xff, 0x21, 1}} {
		if a, e = DecodeBTHome(pkt); e == nil || len(a.Values) > 0 {
			t.Fatal(pkt, a)
		}
	}
}
func TestBTHomeAirQualityUnits(t *testing.T) {
	a, e := DecodeBTHome([]byte{0x40, 0x0d, 10, 0, 0x0e, 20, 0, 0x12, 0xe2, 4})
	if e != nil || len(a.Values) != 3 || a.Values[0].Kind != "pm25" || a.Values[1].Kind != "pm10" || a.Values[2] != (Measurement{"co2", 1250, "ppm"}) {
		t.Fatal(a, e)
	}
}

func FuzzDecodeBTHome(f *testing.F) {
	f.Add([]byte{0x40, 0x11, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		a, e := DecodeBTHome(b)
		if len(a.Values) > 32 || e != nil && len(a.Values) != 0 {
			t.Fatal("unbounded or partial report")
		}
	})
}
func TestMQTTSubscribeAndCancel(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		client, server := net.Pipe()
		opts := Options{AllowPlaintext: true, DialContext: func(_ context.Context, n, address string) (net.Conn, error) {
			if n != "tcp" || address != "192.168.10.2:1883" {
				t.Fatal(n, address)
			}
			return client, nil
		}}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		topic := "house/door"
		done := make(chan error, 1)
		go func() {
			defer server.Close()
			k, b, e := mqttRead(server)
			if e != nil || k != 16 || !bytes.HasPrefix(b, []byte{0, 4, 'M', 'Q', 'T', 'T', 4, 2}) {
				done <- ErrMalformed
				return
			}
			mqttWrite(server, 32, []byte{0, 0})
			k, b, e = mqttRead(server)
			if e != nil || k != 130 || !bytes.Equal(b, append(append([]byte{0, 1}, mqttField(topic)...), 0)) {
				done <- ErrMalformed
				return
			}
			mqttWrite(server, 144, []byte{0, 1, 0})
			if wrong {
				mqttWrite(server, 48, append(mqttField("other/door"), 1))
			} else {
				mqttWrite(server, 49, append(mqttField(topic), '0'))
				mqttWrite(server, 48, append(mqttField(topic), '1'))
			}
			done <- nil
		}()
		var seen []MQTTMessage
		e := SubscribeMQTT(ctx, Endpoint{URL: "mqtt://192.168.10.2"}, topic, opts, func(m MQTTMessage) error {
			seen = append(seen, m)
			if len(seen) == 2 {
				cancel()
			}
			return nil
		})
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if wrong {
			if !errors.Is(e, ErrMalformed) || len(seen) > 0 {
				t.Fatal(e)
			}
			continue
		}
		if !errors.Is(e, context.Canceled) || len(seen) != 2 || !seen[0].Retained || seen[1].Retained || string(seen[1].Data) != "1" {
			t.Fatal(seen, e)
		}
	}
}
func TestMQTTFailsClosedBeforeDial(t *testing.T) {
	for _, url := range []string{"mqtts://localhost", "mqtts://127.0.0.1", "mqtts://[::1]", "mqtt://192.168.1.1", "mqtts://192.168.1.1?x", "mqtts://user:pass@192.168.1.1", "mqtts://203.0.113.1"} {
		if ValidateMQTT(Endpoint{URL: url}, "door", Options{}) == nil {
			t.Fatal(url)
		}
	}
	for _, topic := range []string{"", "house/#", "+/door", "$SYS/test", "bad\nname"} {
		if ValidateMQTT(Endpoint{URL: "mqtts://192.168.1.2"}, topic, Options{}) == nil {
			t.Fatal(topic)
		}
	}
	if _, _, e := mqttRead(bytes.NewReader([]byte{48, 255, 255, 255, 255})); e == nil {
		t.Fatal("packet too long")
	}
}
