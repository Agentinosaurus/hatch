package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/agentinosaurus/hatch"
)

func TestReview(t *testing.T) {
	b := []hatch.Brand{{Slug: "sample", Reviewed: "1 January 2026", Sources: []string{"https://example.invalid/guide"}, Models: []hatch.Model{
		{Name: "old", Evidence: hatch.Evidence{Sources: []string{"https://example.invalid/guide"}}},
		{Name: "new", Reviewed: "1 February 2026", Evidence: hatch.Evidence{Sources: []string{"https://example.invalid/new"}}},
	}}}
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	calls := 0
	rows, err := review(b, now, 90, false, func(string) string { calls++; return "redirect" })
	if err != nil || len(rows) != 2 || calls != 1 || rows[1].Model != "old" || rows[1].Sources[0].Status != "redirect" {
		t.Fatal(rows, calls, err)
	}
	rows, err = review(b, now, 90, true, nil)
	if err != nil || len(rows) != 3 || rows[2].Due || rows[2].Sources[0].Status != "" {
		t.Fatal(rows, err)
	}
	b[0].Reviewed = "invalid"
	if _, err := review(b, now, 90, true, nil); err == nil {
		t.Fatal("invalid review date")
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLinkReview(t *testing.T) {
	for _, s := range []string{"127.0.0.1:443", "10.0.0.3:443", "192.168.3.8:443", "[::1]:443", "[::ffff:127.0.0.1]:443", "[fc00::8]:443", "169.254.1.1:443", "100.65.0.1:443", "203.0.113.1:80", "bad"} {
		if publicTarget(s) {
			t.Fatal(s)
		}
	}
	client := linkClient()
	calls := 0
	status := 302
	client.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "HEAD" || req.URL.Host != "example.invalid" {
			t.Fatal("unexpected target or method")
		}
		calls++
		return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{"Location": []string{"https://other.invalid/"}}}, nil
	})
	if inspect(client, "http://example.invalid") != "invalid" || inspect(client, "https://user@example") != "invalid" || calls != 0 {
		t.Fatal("unexpected request")
	}
	for code, want := range map[int]string{200: "reachable", 302: "redirect", 404: "missing", 405: "unconfirmed"} {
		status = code
		if got := inspect(client, "https://example.invalid"); got != want {
			t.Fatal(code, got)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}
