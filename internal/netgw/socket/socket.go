// Package socket centralizes Covey-owned OS sockets and system DNS beneath the peer gateway.
package socket

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"time"
)

// Dialer carries the provider's binding, deadline and platform socket controls to the OS.
type Dialer net.Dialer

func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return (*net.Dialer)(d).DialContext(ctx, network, address)
}

func (d *Dialer) DialTLSContext(ctx context.Context, network, address string, config *tls.Config) (net.Conn, error) {
	return (&tls.Dialer{NetDialer: (*net.Dialer)(d), Config: config}).DialContext(ctx, network, address)
}

func DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	return (&Dialer{Timeout: timeout}).DialContext(context.Background(), network, address)
}

func LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

func LookupHost(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupHost(ctx, host)
}

func LookupAddr(ctx context.Context, address string) ([]string, error) {
	return net.DefaultResolver.LookupAddr(ctx, address)
}

func ResolveTCPAddr(network, address string) (*net.TCPAddr, error) {
	return net.ResolveTCPAddr(network, address)
}

func ResolveUDPAddr(network, address string) (*net.UDPAddr, error) {
	return net.ResolveUDPAddr(network, address)
}

var httpTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return t
}()

// HTTPClient keeps the standard proxy, pooling and TLS behavior for non-peer requests.
func HTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Transport: httpTransport, Timeout: timeout}
}
