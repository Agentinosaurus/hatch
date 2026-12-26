package device

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/agentinosaurus/hatch"
	"github.com/icholy/digest"
)

const maxDocument = 256 << 10

// Resolve vendor service paths only at the selected origin. Even a different
// port may be an unrelated service on a gateway.
func (ep *endpoint) service(raw string) (*endpoint, error) {
	u, e := url.Parse(strings.TrimSpace(raw))
	if e != nil || len(raw) > 2048 || !clean(u.Path, 2048) || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.Contains(raw, "\\") || u.Host == "" && !strings.HasPrefix(u.Path, "/") {
		return nil, hatch.Blocked
	}
	u = ep.u.ResolveReference(u)
	if ep.u.Scheme != u.Scheme || ep.u.Hostname() != u.Hostname() || port(ep.u) != port(u) {
		return nil, hatch.Blocked
	}
	out := *ep
	out.u = u
	return &out, nil
}

func port(u *url.URL) string {
	if u.Port() != "" {
		return u.Port()
	}
	switch u.Scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	case "rtsp":
		return "554"
	default:
		return "322"
	}
}

func (ep *endpoint) post(ctx context.Context, content, body string, withDigest bool) ([]byte, error) {
	return ep.request(ctx, "POST", content, body, withDigest, "")
}
func (ep *endpoint) request(ctx context.Context, method, content, body string, withDigest bool, auth string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tr := &http.Transport{DialContext: ep.dial, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384, TLSHandshakeTimeout: 4 * time.Second}
	defer tr.CloseIdleConnections()
	tr.TLSClientConfig = ep.tls
	for {
		req, e := http.NewRequestWithContext(ctx, method, ep.u.String(), strings.NewReader(body))
		if e != nil {
			return nil, hatch.InvalidSource
		}
		if content != "" {
			req.Header.Set("Content-Type", content)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		// RoundTrip never follows a redirect. Never retry a write on a transport error.
		res, e := tr.RoundTrip(req)
		if e != nil {
			return nil, failure(ctx, e)
		}
		if res.StatusCode == 401 && withDigest && ep.user != "" && auth == "" {
			res.Body.Close()
			ch, e := digest.FindChallenge(res.Header)
			if e != nil || !strings.EqualFold(ch.Algorithm, "SHA-256") || !ch.SupportsQOP("auth") || !clean(ch.Realm, 256) || !clean(ch.Nonce, 512) {
				return nil, hatch.Rejected
			}
			cred, e := digest.Digest(ch, digest.Options{Method: "POST", URI: ep.u.RequestURI(), Count: 1, Username: ep.user, Password: ep.pass})
			if e != nil {
				return nil, hatch.Rejected
			}
			auth = cred.String()
			continue
		}
		defer res.Body.Close()
		switch {
		case res.StatusCode == 401 || res.StatusCode == 403:
			return nil, hatch.Rejected
		case res.StatusCode >= 300 && res.StatusCode < 400:
			return nil, hatch.Redirected
		case res.StatusCode == 404 || res.StatusCode == 405:
			return nil, ErrUnsupported
		case res.StatusCode != 200 && !(res.StatusCode == 500 && !withDigest && method == "POST"):
			return nil, hatch.Unavailable
		}
		buf, e := io.ReadAll(io.LimitReader(res.Body, maxDocument+1))
		if e != nil {
			return nil, failure(ctx, e)
		}
		if len(buf) > maxDocument {
			return nil, ErrMalformed
		}
		if res.StatusCode == 500 {
			if strings.Contains(string(buf), "NotAuthorized") {
				return nil, hatch.Rejected
			}
			return nil, ErrUnsupported
		}
		return buf, nil
	}
}
