// The reverse proxy from the peer server to an add-on's program: streams, upgrades and errors unchanged.
package server

import (
	"io"
	"log"
	"net/http"
	"net/http/httputil"
)

func newProgramProxy(transport http.RoundTripper, cert, addr string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", "covey"
			p.Out.Header.Set(peerCertHeader, cert)
			p.Out.Header.Set(peerAddrHeader, addr)
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				failMessage(w, http.StatusServiceUnavailable, "service_unavailable", "This add-on did not start on the other device.")
			}
		},
	}
}
