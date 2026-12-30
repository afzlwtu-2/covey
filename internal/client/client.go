// Package client uses an injected byte-stream transport, never feature-specific sockets.
package client

import (
	"bytes"
	"context"
	"covey/internal/auth"
	"covey/internal/netgw"
	"covey/internal/netstats"
	"covey/internal/storage"
	"covey/internal/transport"
	"covey/protocol"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cespare/xxhash/v2"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

type Client struct {
	HTTP             *http.Client
	StreamHTTP       *http.Client
	Endpoint, PeerID string
	SelfID           string
	Store            *storage.Store
}

type streamDialer interface {
	Dial(context.Context, transport.Candidate) (net.Conn, error)
}

// EndpointHeader carries the caller's own agent endpoint. A peer saves it when it matches
// the connection's source address, so it can reach this device directly after a network
// change without waiting for mDNS.
const EndpointHeader = "X-Covey-Endpoint"

var announce atomic.Value // string

// SetAnnounce sets the agent endpoint this process sends with every request ("" for none).
func SetAnnounce(endpoint string) { announce.Store(endpoint) }

// Announced is the endpoint set with SetAnnounce.
func Announced() string {
	v, _ := announce.Load().(string)
	return v
}

func New(id *auth.Identity, s *storage.Store, p streamDialer, c transport.Candidate) *Client {
	h := &http.Transport{Proxy: nil, TLSClientConfig: id.ClientTLS(c.DeviceID), ForceAttemptHTTP2: false, MaxIdleConnsPerHost: 2, IdleConnTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second, ExpectContinueTimeout: 2 * time.Second, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != c.Endpoint {
			return nil, errors.New("endpoint redirect denied")
		}
		return netgw.Dial(ctx, s, c, p.Dial)
	}}
	guarded := &peerHTTPTransport{Transport: h, store: s, peer: c.DeviceID}
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirect denied") }
	return &Client{
		HTTP:       &http.Client{Transport: guarded, Timeout: 3 * time.Minute, CheckRedirect: noRedirect},
		StreamHTTP: &http.Client{Transport: guarded, CheckRedirect: noRedirect},
		Endpoint:   c.Endpoint,
		PeerID:     c.DeviceID,
		SelfID:     id.ID,
		Store:      s,
	}
}

// NewGateway creates a peer client whose connections are opened through the unified network
// gateway (dynamic route selection, automatic wake-on-demand when a peer sleeps, and seamless
// reconnect on link/transport drops). dial must return an unencrypted net.Conn obtained via
// netgw.Dial; http.Transport applies pinned mTLS via id.ClientTLS(peerID).
func NewGateway(id *auth.Identity, s *storage.Store, peerID string, dial func(context.Context) (net.Conn, error)) *Client {
	const gatewayHost = "covey-gateway.local"
	h := &http.Transport{
		Proxy:                 nil,
		TLSClientConfig:       id.ClientTLS(peerID),
		ForceAttemptHTTP2:     false,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       15 * time.Second,
		ResponseHeaderTimeout: 45 * time.Second,
		ExpectContinueTimeout: 2 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != gatewayHost+":443" && addr != gatewayHost {
				return nil, errors.New("endpoint redirect denied")
			}
			return dial(ctx)
		},
	}
	guarded := &peerHTTPTransport{Transport: h, store: s, peer: peerID}
	noRedirect := func(*http.Request, []*http.Request) error { return errors.New("redirect denied") }
	return &Client{
		HTTP:       &http.Client{Transport: guarded, Timeout: 3 * time.Minute, CheckRedirect: noRedirect},
		StreamHTTP: &http.Client{Transport: guarded, CheckRedirect: noRedirect},
		Endpoint:   gatewayHost,
		PeerID:     peerID,
		SelfID:     id.ID,
		Store:      s,
	}
}

type peerHTTPTransport struct {
	*http.Transport
	store *storage.Store
	peer  string
}

func (t *peerHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	feature := netgw.Feature(req.URL.Path)
	if err := netgw.Check(req.Context(), t.store, t.peer, feature); err != nil {
		return nil, err
	}
	if err := netgw.DefaultSwitcher.WaitIfSwitching(req.Context(), t.peer); err != nil {
		return nil, err
	}
	ctx := netgw.WithFeature(req.Context(), feature)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			meter := netstats.MeterOf(info.Conn)
			meter.SetService(netstats.ServiceForPath(req.URL.Path))
			meter.SetPeerFeature(t.peer, feature)
		},
	})
	res, err := t.Transport.RoundTrip(req.WithContext(ctx))
	if err != nil &&
		(req.Method == http.MethodGet || req.Method == http.MethodHead) &&
		netgw.IsTransientLinkError(err) &&
		req.Context().Err() == nil {
		// Pause briefly for any active transport switchover, then retry once on a fresh conn.
		t.Transport.CloseIdleConnections()
		if werr := netgw.DefaultSwitcher.WaitIfSwitching(req.Context(), t.peer); werr == nil {
			res, err = t.Transport.RoundTrip(req.WithContext(ctx))
		}
	}
	return res, err
}

func (c *Client) Close() { c.HTTP.CloseIdleConnections() }
func (c *Client) request(ctx context.Context, method, path string, query url.Values, body any) (*http.Response, error) {
	return c.doRequest(c.HTTP, ctx, method, path, query, body)
}
func (c *Client) doRequest(httpClient *http.Client, ctx context.Context, method, path string, query url.Values, body any) (*http.Response, error) {
	if path != "/v1/pair" && path != "/v1/pair/tailnet" {
		p, err := c.Store.Peer(c.PeerID)
		if err != nil || p.Status != "paired" {
			return nil, storage.ErrDenied
		}
	}
	var b io.Reader
	if body != nil {
		v, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		b = bytes.NewReader(v)
	}
	u := url.URL{Scheme: "https", Host: c.Endpoint, Path: path, RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), b)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Covey-Version", "1")
	if ep := Announced(); ep != "" {
		req.Header.Set(EndpointHeader, ep)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	end := netstats.Begin(netstats.ServiceForPath(path), netstats.DirectionOut, c.PeerID)
	res, err := httpClient.Do(req)
	if err != nil {
		end()
		return nil, err
	}
	res, err = expectDeviceResponse(res)
	if err != nil {
		end()
		return nil, err
	}
	res.Body = &endingBody{ReadCloser: res.Body, end: end}
	return res, nil
}

// endingBody ends a request's activity when the caller closes the response.
type endingBody struct {
	io.ReadCloser
	end func()
}

func (b *endingBody) Close() error {
	b.end()
	return b.ReadCloser.Close()
}

func expectDeviceResponse(res *http.Response) (*http.Response, error) {
	if res.StatusCode < 200 || res.StatusCode > 299 {
		defer res.Body.Close()
		var e protocol.Error
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&e)
		if e.Message != "" && e.Message != e.Code {
			return nil, fmt.Errorf("remote %d: %s (%s)", res.StatusCode, e.Message, e.Code)
		}
		return nil, fmt.Errorf("remote %d: %s", res.StatusCode, e.Code)
	}
	if res.Header.Get("X-Covey-Version") != "1" {
		res.Body.Close()
		return nil, errors.New("unsupported response protocol")
	}
	return res, nil
}

func (c *Client) SendSharedFile(ctx context.Context, name, digest string, size int64, payload io.Reader, out any) error {
	query := url.Values{"name": {name}, "xxh64": {digest}}
	if size == 0 {
		payload = http.NoBody
	}
	return c.uploadShare(ctx, "/v1/share/file", query, size, payload, out)
}

func (c *Client) SendSharedFolder(ctx context.Context, name, codec string, payload io.Reader, out any) error {
	query := url.Values{"name": {name}, "codec": {codec}}
	return c.uploadShare(ctx, "/v1/share/folder", query, -1, payload, out)
}

func (c *Client) SendManagedTree(ctx context.Context, root, folder, name string, payload io.Reader, out any) error {
	query := url.Values{"root": {root}, "path": {folder}, "name": {name}}
	return c.uploadShare(ctx, "/v1/termux-files/upload", query, -1, payload, out)
}

func (c *Client) RemoveVerifiedTermuxFiles(ctx context.Context, request protocol.VerifiedRemoval) (map[string]bool, error) {
	res, err := c.doRequest(c.StreamHTTP, ctx, http.MethodPost, "/v1/termux-files/remove-verified", nil, request)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var result map[string]bool
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result)
	return result, err
}

func (c *Client) uploadShare(ctx context.Context, path string, query url.Values, size int64, payload io.Reader, out any) error {
	if p, err := c.Store.Peer(c.PeerID); err != nil || p.Status != "paired" {
		return storage.ErrDenied
	}
	target := url.URL{Scheme: "https", Host: c.Endpoint, Path: path, RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), payload)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("X-Covey-Version", "1")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Expect", "100-continue")
	defer netstats.Begin(netstats.ServiceForPath(path), netstats.DirectionOut, c.PeerID)()
	res, err := c.StreamHTTP.Do(req)
	if err != nil {
		return err
	}
	res, err = expectDeviceResponse(res)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(out)
}
func (c *Client) JSON(ctx context.Context, path string, q url.Values, out any) error {
	res, err := c.request(ctx, "GET", path, q, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out)
}
func (c *Client) PostJSON(ctx context.Context, path string, reqBody, out any) error {
	res, err := c.request(ctx, "POST", path, nil, reqBody)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out)
}

type SpeedTestResult struct {
	Bytes        int64   `json:"bytes"`
	MiB          float64 `json:"mib"`
	Seconds      float64 `json:"seconds"`
	MiBPerSecond float64 `json:"mib_per_second"`
}

// SpeedTest streams data over the active mTLS route for `seconds` seconds and calculates MiB/s.
func (c *Client) SpeedTest(ctx context.Context, seconds int) (SpeedTestResult, error) {
	if seconds < 1 {
		seconds = 5
	}
	if seconds > 15 {
		seconds = 15
	}
	q := url.Values{"seconds": {strconv.Itoa(seconds)}}
	res, err := c.doRequest(c.StreamHTTP, ctx, "GET", "/v1/speedtest", q, nil)
	if err != nil {
		return SpeedTestResult{}, err
	}
	defer res.Body.Close()
	buf := make([]byte, 128<<10)
	start := time.Now()
	// Stop reading at the requested time: over a relay the server finishes early and data
	// already queued would otherwise stretch the test and lower the figure.
	stop := time.AfterFunc(time.Duration(seconds)*time.Second, func() { res.Body.Close() })
	n, err := io.CopyBuffer(io.Discard, res.Body, buf)
	timedOut := !stop.Stop()
	if err != nil && !(timedOut && n > 0) {
		return SpeedTestResult{}, err
	}
	elapsed := time.Since(start).Seconds()
	if elapsed <= 0.001 {
		elapsed = float64(seconds)
	}
	mib := float64(n) / (1024 * 1024)
	return SpeedTestResult{
		Bytes:        n,
		MiB:          mib,
		Seconds:      elapsed,
		MiBPerSecond: mib / elapsed,
	}, nil
}
func (c *Client) RequestPair(ctx context.Context, inv protocol.Invitation, name string) (protocol.PairStatus, error) {
	var status protocol.PairStatus
	if inv.Version != 1 || inv.ID != c.PeerID || time.Now().After(inv.Expires) {
		return status, errors.New("invitation expired or invalid")
	}
	if err := c.Store.CheckOwnerPair(ctx, c.SelfID, inv.ID); err != nil {
		return status, err
	}
	res, err := c.request(ctx, "POST", "/v1/pair", nil, protocol.PairRequest{Token: inv.Token, Name: name})
	if err != nil {
		return status, err
	}
	defer res.Body.Close()
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&status)
	if err != nil {
		return status, err
	}
	peerName := status.Name
	if peerName == "" {
		peerName = inv.Name
	}
	if peerName == "" {
		peerName = "Covey device"
	}
	// The reply is read over the connection pinned to the inviter's key, so "paired" is theirs.
	trust := "outbound"
	if status.Status == "paired" {
		trust = "paired"
	}
	if err = c.Store.TrustOutbound(inv.ID, peerName, trust); err != nil {
		return status, err
	}
	// An invitation that paired at once was scanned in the app: the device starts with every
	// service off here too. Manual invitations (install over SSH) finish in FinishPair instead.
	if trust == "paired" {
		if err = c.Store.DefaultAccessOff(ctx, inv.ID); err != nil {
			return status, err
		}
	}
	return status, nil
}

var ErrPairApprovalPending = errors.New("remote approval still pending")

func (c *Client) FinishPair(ctx context.Context) error {
	res, err := c.request(ctx, "GET", "/v1/pair", nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var v protocol.PairStatus
	if err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&v); err != nil {
		return err
	}
	if v.Status != "paired" {
		return ErrPairApprovalPending
	}
	p, err := c.Store.Peer(c.PeerID)
	if err != nil {
		return err
	}
	return c.Store.TrustOutbound(c.PeerID, p.Name, "paired")
}
func (c *Client) ReadRange(ctx context.Context, root, path string, offset, length int64) ([]byte, error) {
	q := url.Values{"root": {root}, "path": {path}, "offset": {strconv.FormatInt(offset, 10)}, "length": {strconv.FormatInt(length, 10)}}
	res, err := c.request(ctx, "GET", "/v1/files/range", q, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, length+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != length {
		return nil, errors.New("range size mismatch; source changed")
	}
	hash := xxhash.New()
	hash.Write(data)
	if hex.EncodeToString(hash.Sum(nil)) != res.Header.Get("X-Chunk-XXH64") {
		return nil, errors.New("chunk checksum mismatch")
	}
	return data, nil
}
func (c *Client) OpenTar(ctx context.Context, root, path, codec string, excludes ...string) (io.ReadCloser, string, error) {
	if codec == "" {
		codec = "adaptive"
	}
	q := url.Values{"root": {root}, "path": {path}, "codec": {codec}}
	for _, excluded := range excludes {
		q.Add("exclude", excluded)
	}
	res, err := c.openDownload(ctx, "/v1/files/tar", q)
	if err != nil {
		return nil, "", err
	}
	actualCodec := res.Header.Get("X-Archive-Codec")
	if actualCodec == "" {
		actualCodec = "none"
	}
	return res.Body, actualCodec, nil
}
func (c *Client) OpenStream(ctx context.Context, root, path string, offset int64) (io.ReadCloser, error) {
	q := url.Values{"root": {root}, "path": {path}, "offset": {strconv.FormatInt(offset, 10)}}
	res, err := c.openDownload(ctx, "/v1/files/stream", q)
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// OfferRelays gives the connected device this owner's covey-relays.
func (c *Client) OfferRelays(ctx context.Context, offer protocol.RelayOffer) (protocol.RelayOfferResponse, error) {
	var out protocol.RelayOfferResponse
	err := c.PostJSON(ctx, protocol.RelayOfferPath, offer, &out)
	return out, err
}

// Introduce asks the connected device to pair with another of this device's paired devices
// (or, with Action "remove", to take such an introduction back). The connected device must
// have given this device the "introduce" access.
func (c *Client) Introduce(ctx context.Context, req protocol.IntroduceRequest) (protocol.IntroduceResponse, error) {
	var out protocol.IntroduceResponse
	err := c.PostJSON(ctx, protocol.IntroducePath, req, &out)
	return out, err
}
