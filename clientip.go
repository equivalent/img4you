package main

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// cloudflareRanges are Cloudflare's published edge address blocks, from
// https://www.cloudflare.com/ips-v4 and https://www.cloudflare.com/ips-v6.
// TestCloudflareRangesMatchPublishedList fails when Cloudflare changes them.
var cloudflareRanges = mustPrefixes(
	"173.245.48.0/20",
	"103.21.244.0/22",
	"103.22.200.0/22",
	"103.31.4.0/22",
	"141.101.64.0/18",
	"108.162.192.0/18",
	"190.93.240.0/20",
	"188.114.96.0/20",
	"197.234.240.0/22",
	"198.41.128.0/17",
	"162.158.0.0/15",
	"104.16.0.0/13",
	"104.24.0.0/14",
	"172.64.0.0/13",
	"131.0.72.0/22",
	"2400:cb00::/32",
	"2606:4700::/32",
	"2803:f800::/32",
	"2405:b500::/32",
	"2405:8100::/32",
	"2a06:98c0::/29",
	"2c0f:f248::/32",
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, c := range cidrs {
		out[i] = netip.MustParsePrefix(c)
	}
	return out
}

func isCloudflare(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range cloudflareRanges {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// clientIP returns the uploader's address, used for the per-IP upload limit. In production a request goes Cloudflare -> kamal-proxy -> app,
// but the server's own address is public, so a client can also skip
// Cloudflare and talk to kamal-proxy directly with a forged CF-Connecting-IP.
// The header is therefore trusted only when the connecting peer is a
// Cloudflare edge; otherwise the peer itself is the client.
func clientIP(r *http.Request) string {
	peer := peerIP(r)
	if isCloudflare(peer) {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			if _, err := netip.ParseAddr(cf); err == nil {
				return cf
			}
		}
	}
	return peer
}

// peerIP is the address that opened the connection to the edge in front of
// the app. kamal-proxy (forward_headers off) replaces any X-Forwarded-For a
// client sends with that address, so the last entry is the real peer. With
// no proxy in front (local runs, tests) it is the socket address.
func peerIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
			return ip
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
