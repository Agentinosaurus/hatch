package device

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/agentinosaurus/hatch"
)

// MQTTMessage is a single QoS 0 publication. Retained values are snapshots.
type MQTTMessage struct {
	Data     []byte
	Retained bool
}

func mqttTarget(ep Endpoint, topic string, opts Options) (*endpoint, error) {
	u, e := url.Parse(ep.URL)
	if e != nil || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || topic == "" || !clean(topic, 256) || strings.ContainsAny(topic, "+#") || strings.HasPrefix(topic, "$") {
		return nil, hatch.InvalidSource
	}
	port := "8883"
	switch u.Scheme {
	case "mqtt":
		port = "1883"
		u.Scheme = "http"
	case "mqtts":
		u.Scheme = "https"
	default:
		return nil, hatch.InvalidSource
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, hatch.InvalidSource
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), port)
	}
	ep.URL = u.String()
	return parseTarget(ep, false, opts)
}

// ValidateMQTT checks an exact, private-LAN subscription without dialing.
func ValidateMQTT(ep Endpoint, topic string, opts Options) error {
	_, err := mqttTarget(ep, topic, opts)
	return err
}

func mqttField(s string) []byte { return append([]byte{byte(len(s) >> 8), byte(len(s))}, s...) }
func mqttWrite(conn net.Conn, kind byte, body []byte) error {
	p := []byte{kind}
	for n := len(body); ; n /= 128 {
		if n < 128 {
			p = append(p, byte(n))
			break
		}
		p = append(p, byte(n%128)|128)
	}
	conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := conn.Write(append(p, body...))
	return err
}
func mqttRead(r io.Reader) (byte, []byte, error) {
	var header [2]byte
	if _, e := io.ReadFull(r, header[:]); e != nil {
		return 0, nil, ErrInterrupted
	}
	n := 0
	for shift := 0; shift <= 14; shift += 7 {
		if shift > 0 {
			if _, e := io.ReadFull(r, header[1:]); e != nil {
				return 0, nil, ErrInterrupted
			}
		}
		n |= int(header[1]&127) << shift
		if n > 16384 {
			return 0, nil, ErrMalformed
		}
		if header[1] < 128 {
			b := make([]byte, n)
			if _, e := io.ReadFull(r, b); e != nil {
				return 0, nil, ErrInterrupted
			}
			return header[0], b, nil
		}
	}
	return 0, nil, ErrMalformed
}

// SubscribeMQTT uses MQTT 3.1.1 clean sessions, one exact topic, no publish,
// persistence, redirects or background retries. A callback error stops the session.
func SubscribeMQTT(ctx context.Context, ep Endpoint, topic string, opts Options, fn func(MQTTMessage) error) error {
	if fn == nil {
		return hatch.InvalidSource
	}
	t, e := mqttTarget(ep, topic, opts)
	if e != nil {
		return e
	}
	c, e := t.dial(ctx, "tcp", t.u.Host)
	if e != nil {
		return ErrInterrupted
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	var conn net.Conn = c
	if t.u.Scheme == "https" {
		secure := tls.Client(c, t.tls)
		if secure.HandshakeContext(ctx) != nil {
			return ErrInterrupted
		}
		conn = secure
	}
	var id [10]byte
	if _, e = rand.Read(id[:]); e != nil {
		return e
	}
	hello := append(mqttField("MQTT"), 4, 2, 0, 30)
	hello = append(hello, mqttField("h"+hex.EncodeToString(id[:]))...)
	if ep.Username != "" {
		hello[7] |= 128
		hello = append(hello, mqttField(ep.Username)...)
	}
	if ep.Password != "" {
		hello[7] |= 64
		hello = append(hello, mqttField(ep.Password)...)
	}
	if mqttWrite(conn, 16, hello) != nil {
		return ErrInterrupted
	}
	k, b, e := mqttRead(conn)
	if e != nil {
		return e
	}
	if k != 32 || len(b) != 2 || b[0] != 0 || b[1] != 0 {
		return ErrDenied
	}
	sub := append([]byte{0, 1}, mqttField(topic)...)
	if mqttWrite(conn, 130, append(sub, 0)) != nil {
		return ErrInterrupted
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if mqttWrite(conn, 192, nil) != nil {
					c.Close()
					return
				}
			}
		}
	}()
	accepted := false
	var early []MQTTMessage
	for ctx.Err() == nil {
		if accepted {
			conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		}
		k, b, e = mqttRead(conn)
		if e != nil {
			return e
		}
		switch k {
		case 144:
			if accepted || len(b) != 3 || b[0] != 0 || b[1] != 1 || b[2] != 0 {
				return ErrDenied
			}
			accepted = true
			for _, m := range early {
				if e = fn(m); e != nil {
					return e
				}
			}
			early = nil
		case 208:
			if len(b) != 0 {
				return ErrMalformed
			}
		case 48, 49:
			if len(b) < 2+len(topic) || int(binary.BigEndian.Uint16(b)) != len(topic) || string(b[2:2+len(topic)]) != topic {
				return ErrMalformed
			}
			m := MQTTMessage{b[2+len(topic):], k == 49}
			if !accepted {
				if len(early) >= 4 {
					return ErrMalformed
				}
				early = append(early, m)
				continue
			}
			if e = fn(m); e != nil {
				return e
			}
		default:
			return ErrMalformed
		}
	}
	return ctx.Err()
}
