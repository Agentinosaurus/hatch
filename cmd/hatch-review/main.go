// Command hatch-review lists catalogue entries whose references need review.
// By default it is fully offline. Maintainers can opt into link checks.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"time"

	"github.com/agentinosaurus/hatch"
)

type reference struct {
	URL    string `json:"url"`
	Status string `json:"status,omitempty"`
}
type record struct {
	Brand    string      `json:"brand"`
	Model    string      `json:"model,omitempty"`
	Reviewed string      `json:"reviewed"`
	Due      bool        `json:"due"`
	Sources  []reference `json:"sources"`
}

func review(brands []hatch.Brand, now time.Time, days int, all bool, check func(string) string) ([]record, error) {
	records := []record{}
	cached := map[string]string{}
	add := func(brand, model, date string, links []string) error {
		d, err := time.Parse("2 January 2006", date)
		if err != nil || d.After(now) || len(links) == 0 {
			return fmt.Errorf("invalid references for %s %s", brand, model)
		}
		r := record{Brand: brand, Model: model, Reviewed: d.Format(time.DateOnly), Due: !d.AddDate(0, 0, days).After(now)}
		if !all && !r.Due {
			return nil
		}
		for _, link := range links {
			ref := reference{URL: link}
			if check != nil {
				if _, ok := cached[link]; !ok {
					cached[link] = check(link)
				}
				ref.Status = cached[link]
			}
			r.Sources = append(r.Sources, ref)
		}
		records = append(records, r)
		return nil
	}
	for _, b := range brands {
		if err := add(b.Slug, "", b.Reviewed, b.Sources); err != nil {
			return nil, err
		}
		for _, m := range b.Models {
			date := m.Reviewed
			if date == "" {
				date = b.Reviewed
			}
			if err := add(b.Slug, m.Name, date, m.Evidence.Sources); err != nil {
				return nil, err
			}
		}
	}
	return records, nil
}

// Only the bundled HTTPS references may be queried. No proxy credentials,
// redirect following or body downloads. Check the IP actually dialed.
func publicTarget(address string) bool {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || ap.Port() != 443 {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func linkClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" {
			return nil, fmt.Errorf("non-HTTPS target")
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			target := netip.AddrPortFrom(ip, 443).String()
			if !publicTarget(target) {
				continue
			}
			conn, err := dialer.DialContext(ctx, network, target)
			if err == nil {
				return conn, nil
			}
		}
		return nil, fmt.Errorf("no available public address")
	}, MaxResponseHeaderBytes: 64 << 10}
	return &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func inspect(client *http.Client, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" && u.Port() != "443" || u.Fragment != "" {
		return "invalid"
	}
	response, err := client.Head(raw)
	if err != nil {
		return "unconfirmed"
	}
	response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return "reachable"
	case response.StatusCode >= 300 && response.StatusCode < 400:
		return "redirect"
	case response.StatusCode == http.StatusNotFound, response.StatusCode == http.StatusGone:
		// Some vendors return 404 on HEAD for live product pages. Report
		// the observation without declaring the reference dead.
		return fmt.Sprintf("head_%d", response.StatusCode)
	default:
		return "unconfirmed"
	}
}

func main() {
	days := flag.Int("days", 90, "review interval in days")
	all := flag.Bool("all", false, "include entries not yet due")
	links := flag.Bool("links", false, "issue one HTTPS HEAD per distinct reference in the report")
	summary := flag.Bool("summary", false, "show offline catalogue coverage, independent of review dates")
	flag.Parse()
	if *days < 1 || *days > 3650 || flag.NArg() != 0 || *summary && flag.NFlag() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if *summary {
		if err := json.NewEncoder(os.Stdout).Encode(coverage()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var check func(string) string
	if *links {
		client := linkClient()
		defer client.CloseIdleConnections()
		check = func(raw string) string { return inspect(client, raw) }
	}
	records, err := review(hatch.Catalog(), time.Now().UTC(), *days, *all, check)
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(records)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
