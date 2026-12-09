package httpserver

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Rotate resolved addresses across new connections, rather than spending every
// retry on the same unreachable CDN address. TLS still verifies the hostname.
func newUpdateClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	var next atomic.Uint64
	dialer := &net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || net.ParseIP(host) != nil {
			return dialer.DialContext(ctx, network, address)
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addresses) == 0 {
			return dialer.DialContext(ctx, network, address)
		}
		start := int(next.Add(1)-1) % len(addresses)
		for offset := range addresses {
			ip := addresses[(start+offset)%len(addresses)].String()
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
			if dialErr == nil {
				return conn, nil
			}
			err = dialErr
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, err
	}
	return &http.Client{Transport: transport, Timeout: 8 * time.Second}
}
