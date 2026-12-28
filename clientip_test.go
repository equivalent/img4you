package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientIPTrustsCloudflareHeaderOnlyFromCloudflare(t *testing.T) {
	cases := []struct {
		name, remote, xff, cf, want string
	}{
		{"socket peer", "198.51.100.2:5555", "", "", "198.51.100.2"},
		{"proxy peer", "10.0.0.5:80", "192.0.2.9", "", "192.0.2.9"},
		{"last forwarded entry wins", "10.0.0.5:80", "6.6.6.6, 192.0.2.9", "", "192.0.2.9"},
		{"cloudflare edge v4", "10.0.0.5:80", "172.70.1.1", "203.0.113.7", "203.0.113.7"},
		{"cloudflare edge v6", "10.0.0.5:80", "2606:4700:10::1", "2001:db8::1", "2001:db8::1"},
		{"forged header, not cloudflare", "10.0.0.5:80", "192.0.2.50", "198.51.100.183", "192.0.2.50"},
		{"forged header, no proxy", "198.51.100.2:5555", "", "203.0.113.7", "198.51.100.2"},
		{"cloudflare edge, junk header", "10.0.0.5:80", "172.70.1.1", "not-an-ip", "172.70.1.1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if c.cf != "" {
			r.Header.Set("CF-Connecting-IP", c.cf)
		}
		if got := clientIP(r); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCloudflareRangesMatchPublishedList fails when Cloudflare's published
// edge ranges no longer match cloudflareRanges. It needs the internet and is
// skipped when Cloudflare cannot be reached.
func TestCloudflareRangesMatchPublishedList(t *testing.T) {
	if testing.Short() {
		t.Skip("needs network")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	published := map[string]bool{}
	for _, url := range []string{"https://www.cloudflare.com/ips-v4", "https://www.cloudflare.com/ips-v6"} {
		resp, err := client.Get(url)
		if err != nil {
			t.Skipf("cannot reach Cloudflare: %v", err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Skipf("cannot read %s: status %d, %v", url, resp.StatusCode, err)
		}
		for _, line := range strings.Fields(string(body)) {
			published[line] = true
		}
	}
	ours := map[string]bool{}
	for _, p := range cloudflareRanges {
		ours[p.String()] = true
		if !published[p.String()] {
			t.Errorf("%s is no longer published by Cloudflare", p)
		}
	}
	for p := range published {
		if !ours[p] {
			t.Errorf("Cloudflare publishes %s, add it to cloudflareRanges", p)
		}
	}
}
