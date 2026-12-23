package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Homey embeds the LAN IPv4 address in its local HTTPS name. On a DNS
// failure, change only the TCP destination. TLS still verifies the original
// hostname, and no HTTP request (including a write) needs to be replayed.
func localTransport(baseURL string) http.RoundTripper {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	label, ok := strings.CutSuffix(host, ".homey.homeylocal.com")
	if !ok || strings.Contains(label, ".") {
		return nil
	}
	ip, err := netip.ParseAddr(strings.ReplaceAll(label, "-", "."))
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return nil
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	target := net.JoinHostPort(host, port)
	fallback := net.JoinHostPort(ip.String(), port)

	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok || base.DialContext == nil {
		return nil
	}
	tr := base.Clone()
	dial := base.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !strings.EqualFold(addr, target) {
			return dial(ctx, network, addr) // Proxy or another destination.
		}
		first, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		conn, err := dial(first, network, addr)
		var dnsErr *net.DNSError
		if !errors.As(err, &dnsErr) || ctx.Err() != nil {
			return conn, err
		}
		return dial(ctx, network, fallback)
	}
	return tr
}
