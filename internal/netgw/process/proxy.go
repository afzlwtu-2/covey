// Runs a private authenticated loopback proxy for managed tools that honor proxy variables.
package process

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	gwsocket "covey/internal/netgw/socket"
	"covey/internal/netstats"
)

func proxyFile(state string) string      { return filepath.Join(state, "network-proxy-v1") }
func proxyStatsFile(state string) string { return filepath.Join(state, "network-proxy-stats.json") }

// ProxyBlockedCount returns the live local process proxy's blocked connection count.
func ProxyBlockedCount(state string) int64 {
	if state == "" {
		return 0
	}
	raw, err := os.ReadFile(proxyStatsFile(state))
	if err != nil {
		return 0
	}
	var stats struct {
		Blocked int64 `json:"blocked_connections"`
		PID     int   `json:"pid"`
	}
	if json.Unmarshal(raw, &stats) != nil || stats.Blocked <= 0 {
		return 0
	}
	if stats.PID > 0 {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", stats.PID)); err != nil {
			return 0
		}
	}
	return stats.Blocked
}

func writeProxyBlocked(state string, blocked int64) {
	if state == "" {
		return
	}
	f, err := os.CreateTemp(state, ".network-proxy-stats-*")
	if err != nil {
		return
	}
	err = json.NewEncoder(f).Encode(map[string]any{
		"blocked_connections": blocked,
		"pid":                 os.Getpid(),
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || os.Rename(f.Name(), proxyStatsFile(state)) != nil {
		_ = os.Remove(f.Name())
	}
}

func ProcessProxyAddress(state string) string {
	if state == "" {
		return ""
	}
	policy, err := LoadProcessPolicy(state)
	if err != nil || !policy.Proxy {
		return ""
	}
	raw, err := os.ReadFile(proxyFile(state))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// DialProcess checks resolved IPs rather than trusting a hostname after a second lookup.
func DialProcess(ctx context.Context, state, network, target string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	policy, err := LoadProcessPolicy(state)
	if err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	var addresses []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		addresses = append(addresses, addr)
	} else {
		ips, err := gwsocket.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if addr, ok := netip.AddrFromSlice(ip.IP); ok {
				addresses = append(addresses, addr.Unmap())
			}
		}
	}
	var errs []error
	for _, addr := range addresses {
		if policy.Blocks(addr) {
			errs = append(errs, ErrBlocked)
			continue
		}
		conn, err := dial(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return netstats.Wrap(conn, netstats.Key{Service: netstats.ServiceTerminal, Feature: "process"}), nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return nil, errors.New("no address found")
	}
	return nil, errors.Join(errs...)
}

// ServeProcessProxy binds to loopback only and publishes a private, per-run password.
func ServeProcessProxy(ctx context.Context, state string) error {
	guard, err := os.OpenFile(filepath.Join(state, "network-proxy.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer guard.Close()
	if err := syscall.Flock(int(guard.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	var key [24]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(key[:])
	expected := "Basic " + base64.StdEncoding.EncodeToString([]byte("covey:"+token))
	endpoint := (&url.URL{Scheme: "http", Host: listener.Addr().String(), User: url.UserPassword("covey", token)}).String()
	file, err := os.CreateTemp(state, ".network-proxy-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = io.WriteString(file, endpoint+"\n"); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), proxyFile(state)); err != nil {
		return err
	}
	defer func() {
		if got, _ := os.ReadFile(proxyFile(state)); strings.TrimSpace(string(got)) == endpoint {
			_ = os.Remove(proxyFile(state))
		}
		_ = os.Remove(proxyStatsFile(state))
		_ = os.Remove(ProxyFlowsPath(state))
	}()
	var blockedCount atomic.Int64
	tracker := NewFlowTracker("proxy")
	publishCtx, stopPublish := context.WithCancel(ctx)
	defer stopPublish()
	go publishProxyFlows(publishCtx, state, tracker)
	d := &gwsocket.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := DialProcess(ctx, state, network, addr, d.DialContext)
		if errors.Is(err, ErrBlocked) {
			writeProxyBlocked(state, blockedCount.Add(1))
		}
		return conn, err
	}
	transport := &http.Transport{DialContext: dial, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 45 * time.Second}
	defer transport.CloseIdleConnections()
	server := &http.Server{
		ReadHeaderTimeout: 8 * time.Second,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    32 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			policy, err := LoadProcessPolicy(state)
			if err != nil || !policy.Proxy || subtle.ConstantTimeCompare([]byte(r.Header.Get("Proxy-Authorization")), []byte(expected)) != 1 {
				w.Header().Set("Proxy-Authenticate", `Basic realm="Covey"`)
				http.Error(w, "Covey proxy authorization required", http.StatusProxyAuthRequired)
				return
			}
			pid, proc := lookupRemoteAddrOwner(r.RemoteAddr)
			if r.Method == http.MethodConnect {
				tunnelProcess(w, r, dial, tracker, pid, proc)
				return
			}
			if r.URL.Scheme != "http" || r.URL.Host == "" || r.URL.User != nil {
				http.Error(w, "Expected an HTTP proxy request", http.StatusBadRequest)
				return
			}
			// Close upstream connections after each request so a new rule always sees the dial.
			out := r.Clone(r.Context())
			out.RequestURI, out.Close = "", true
			removeHopHeaders(out.Header)
			target := r.URL.Host
			if !strings.Contains(target, ":") {
				target += ":80"
			}
			res, err := transport.RoundTrip(out)
			if err != nil {
				if errors.Is(err, ErrBlocked) {
					tracker.Start("tcp", target, pid, proc, true)
				}
				http.Error(w, "Cannot reach the destination", http.StatusBadGateway)
				return
			}
			defer res.Body.Close()
			flow := tracker.Start("tcp", target, pid, proc, false)
			defer flow.Close()
			if r.ContentLength > 0 {
				flow.AddTx(r.ContentLength)
			}
			removeHopHeaders(res.Header)
			for k, v := range res.Header {
				w.Header()[k] = v
			}
			w.WriteHeader(res.StatusCode)
			_, _ = io.Copy(FlowWriter{Writer: w, Flow: flow, IsTx: false}, res.Body)
		}),
	}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func removeHopHeaders(header http.Header) {
	for _, list := range header.Values("Connection") {
		for _, name := range strings.Split(list, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		header.Del(name)
	}
}

func lookupRemoteAddrOwner(remoteAddr string) (int, string) {
	_, portStr, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return 0, ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return 0, ""
	}
	return LookupLocalPortOwner("tcp", uint16(port))
}

func publishProxyFlows(ctx context.Context, state string, tracker *FlowTracker) {
	if state == "" {
		return
	}
	path := ProxyFlowsPath(state)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastCount := -1
	for {
		flows := tracker.Snapshot()
		if len(flows) > 0 || lastCount != 0 {
			lastCount = len(flows)
			if f, err := os.CreateTemp(state, ".network-proxy-flows-*"); err == nil {
				err = json.NewEncoder(f).Encode(map[string]any{
					"pid":   os.Getpid(),
					"flows": flows,
				})
				if cerr := f.Close(); err == nil {
					err = cerr
				}
				if err == nil {
					err = os.Rename(f.Name(), path)
				}
				if err != nil {
					_ = os.Remove(f.Name())
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func tunnelProcess(w http.ResponseWriter, r *http.Request, dial func(context.Context, string, string) (net.Conn, error), tracker *FlowTracker, pid int, proc string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Tunnels unavailable", http.StatusServiceUnavailable)
		return
	}
	upstream, err := dial(r.Context(), "tcp", r.Host)
	if err != nil {
		if errors.Is(err, ErrBlocked) {
			tracker.Start("tcp", r.Host, pid, proc, true)
		}
		http.Error(w, "Cannot reach the destination", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err := fmt.Fprint(buffered, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	flow := tracker.Start("tcp", r.Host, pid, proc, false)
	defer flow.Close()
	done := make(chan struct{}, 1)
	go func() {
		_, _ = io.Copy(FlowWriter{Writer: upstream, Flow: flow, IsTx: true}, buffered)
		closeWrite(upstream)
		done <- struct{}{}
	}()
	_, _ = io.Copy(FlowWriter{Writer: client, Flow: flow, IsTx: false}, upstream)
	closeWrite(client)
	_ = client.Close()
	<-done
}

func closeWrite(c net.Conn) {
	if stream, ok := netstats.Unwrap(c).(interface{ CloseWrite() error }); ok {
		_ = stream.CloseWrite()
	} else {
		_ = c.Close()
	}
}
