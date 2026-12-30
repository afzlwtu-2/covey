// The signed list of downloadable packages, where to get it, and bounded downloads from there.
package addonpack

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"covey/internal/fileutil"
	"covey/internal/netgw/socket"
	"covey/protocol"
)

// CatalogName is the signed package list beside the packages on a download server.
const CatalogName = "covey-packages.list"

const (
	catalogMagic = "CoveyCatalog1\n"
	maxCatalog   = 1 << 20
)

// Offer is one downloadable package.
type Offer struct {
	Manifest
	Packed int64 `json:"packed"` // download size
}

// Catalog lists what a download server holds.
type Catalog struct {
	Version  int     `json:"version"`
	Packages []Offer `json:"packages"`
}

// Find returns the offer for a package ID.
func (c Catalog) Find(id string) (Offer, bool) {
	for _, o := range c.Packages {
		if o.ID == id {
			return o, true
		}
	}
	return Offer{}, false
}

// SignCatalog lists signed packages for a download server.
func SignCatalog(offers []Offer, key ed25519.PrivateKey) ([]byte, error) {
	body, err := json.Marshal(Catalog{Version: 1, Packages: offers})
	if err != nil {
		return nil, err
	}
	data := append([]byte(catalogMagic), body...)
	return append(data, ed25519.Sign(key, data)...), nil
}

// ReadCatalog authenticates a package list.
func ReadCatalog(data []byte, publisher string) (Catalog, error) {
	var c Catalog
	key, err := hex.DecodeString(publisher)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return c, errNoPublisher
	}
	n := len(data) - ed25519.SignatureSize
	if n < len(catalogMagic) || !strings.HasPrefix(string(data[:n]), catalogMagic) || !ed25519.Verify(key, data[:n], data[n:]) {
		return c, errors.New("the server's package list is not signed by Covey's publisher")
	}
	if json.Unmarshal(data[len(catalogMagic):n], &c) != nil || c.Version != 1 {
		return Catalog{}, errors.New("the server's package list needs a newer Covey")
	}
	return c, nil
}

var errNoPublisher = errors.New("this build has no package signing key")

// Source is where packages come from. AnyServer is a developer option: it allows another web
// server, also over plain HTTP and on this computer. Packages must be signed either way.
type Source struct {
	URL       string `json:"url"`
	AnyServer bool   `json:"any_server"`
	Default   string `json:"default"`
}

// DefaultURL is the folder of this version's published packages.
func DefaultURL() string {
	return "https://github.com/afzlwtu-2/covey/releases/download/v" + protocol.AppVersion
}

func (s Store) sourcePath() string { return filepath.Join(s.State, "package-source.json") }

// Source reads the download server; anything unreadable means the default.
func (s Store) Source() Source {
	src := Source{Default: DefaultURL()}
	if data, err := os.ReadFile(s.sourcePath()); err == nil && json.Unmarshal(data, &src) != nil {
		src = Source{}
	}
	src.Default = DefaultURL()
	if !src.AnyServer || src.URL == "" {
		src.URL = src.Default
	}
	return src
}

// SetSource saves the developer option and its server ("" for the default one).
func (s Store) SetSource(anyServer bool, address string) (Source, error) {
	if !anyServer {
		if address != "" {
			return Source{}, errors.New("another server needs the developer option")
		}
		if err := os.Remove(s.sourcePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Source{}, err
		}
		return s.Source(), nil
	}
	if address != "" {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return Source{}, errors.New("enter a web address such as http://localhost:8080")
		}
		address = strings.TrimRight(address, "/")
	}
	data, err := json.Marshal(Source{URL: address, AnyServer: true})
	if err != nil {
		return Source{}, err
	}
	if err = fileutil.WriteAtomicSyncDir(s.sourcePath(), data, 0600); err != nil {
		return Source{}, err
	}
	return s.Source(), nil
}

// OnThisDevice reports whether the server is this computer, so a download uses no data.
func (src Source) OnThisDevice() bool {
	u, err := url.Parse(src.URL)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// client follows redirects only to HTTPS, or anywhere on the web with the developer option.
func (src Source) client() *http.Client {
	c := socket.HTTPClient(0)
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || r.URL.Scheme != "https" && !(src.AnyServer && r.URL.Scheme == "http") {
			return errors.New("the download server sent an unsafe redirect")
		}
		return nil
	}
	return c
}

func (src Source) open(ctx context.Context, name string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	res, err := src.client().Do(req)
	if err != nil {
		var dns *net.DNSError
		var op *net.OpError
		if errors.As(err, &dns) || errors.As(err, &op) {
			return nil, fmt.Errorf("could not reach the download server %s", req.URL.Host)
		}
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s has no Covey packages for this version", req.URL.Host)
		}
		return nil, fmt.Errorf("the download server %s answered %s", req.URL.Host, res.Status)
	}
	return res, nil
}

// Offers downloads and authenticates the package list.
func (s Store) Offers(ctx context.Context) (Catalog, error) {
	if s.Publisher == "" {
		return Catalog{}, errNoPublisher
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := s.Source().open(ctx, CatalogName)
	if err != nil {
		return Catalog{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxCatalog))
	if err != nil {
		return Catalog{}, err
	}
	return ReadCatalog(data, s.Publisher)
}

// stalled ends a download that has sent nothing for a minute.
const stalled = time.Minute

// Download installs one offered package and reports progress in bytes. A package already
// installed in this version stays as it is.
func (s Store) Download(ctx context.Context, o Offer, progress func(done, total int64)) error {
	if entries, err := s.List(); err == nil && entries[o.ID].XXH64 == o.XXH64 {
		if _, err = s.Resolve(o.ID); err == nil {
			return nil
		}
	} else if err == nil && Older(o.Version, entries[o.ID].Version) {
		return errors.New("the download server has an older version than the installed one")
	}
	if o.Packed <= 0 || o.Packed > MaxPacked {
		return errors.New("invalid package size")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	res, err := s.Source().open(ctx, o.ID+Extension)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	out, err := os.CreateTemp(s.State, ".package-*"+Extension)
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	idle := time.AfterFunc(stalled, cancel)
	defer idle.Stop()
	done := int64(0)
	n, err := io.Copy(out, io.TeeReader(io.LimitReader(res.Body, o.Packed+1), writerFunc(func(p []byte) {
		idle.Reset(stalled)
		if done += int64(len(p)); progress != nil {
			progress(done, o.Packed)
		}
	})))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("the download stopped before it was complete")
		}
		return err
	}
	if n != o.Packed {
		return errors.New("the download was incomplete")
	}
	if err = s.expect(out.Name(), o); err != nil {
		return err
	}
	_, err = s.Change("install", out.Name())
	return err
}

// expect refuses a correctly signed package that is not the listed one, such as an earlier version.
func (s Store) expect(path string, o Offer) error {
	data, err := readPack(path)
	if err != nil {
		return err
	}
	m, err := ReadManifest(data, s.Publisher)
	if err == nil && m != o.Manifest {
		err = errors.New("the download server sent another package than it lists")
	}
	return err
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }
