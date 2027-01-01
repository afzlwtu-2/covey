// The repositories packages come from: Covey's own and any number the owner adds, each pinned to the key that signed it when it was added.
package addonpack

import (
	"context"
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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"covey/internal/fileutil"
	"covey/internal/netgw/socket"
	"covey/protocol"
	"github.com/cespare/xxhash/v2"
)

// Repo is one source of packages. Everything it serves must be signed with Key.
type Repo struct {
	URL     string `json:"url"`
	Name    string `json:"name"`
	About   string `json:"about,omitempty"`
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
	// Builtin is Covey's own repository. It can be turned off but not removed.
	Builtin bool `json:"builtin,omitempty"`
}

// Listing is a repository with what it offers, as last seen.
type Listing struct {
	Repo
	Packages []Offer `json:"packages"`
	// Seen is when the list was read from the repository (Unix ms, 0 for never).
	Seen  int64  `json:"seen,omitempty"`
	Error string `json:"error,omitempty"`
}

type repoFile struct {
	Version    int    `json:"version"`
	BuiltinOff bool   `json:"builtin_off,omitempty"`
	Repos      []Repo `json:"repos"`
}

// ownRepo is where Covey's own releases are (a variable for tests).
var ownRepo = "https://github.com/afzlwtu-2/covey"

// latest is the folder of a GitHub repository's newest release.
const latest = "/releases/latest/download"

// DefaultURL is the folder of this version's published packages.
func DefaultURL() string {
	return ownRepo + "/releases/download/v" + protocol.AppVersion
}

// githubPage finds the packages behind the address of a GitHub project's page, which is what
// people copy: the project and its releases page mean the newest release, a release's page that one.
var githubPage = regexp.MustCompile(`^(https://github\.com/[\w.-]+/[\w.-]+?)(?:\.git)?(?:/releases(?:/latest|/tag/([^/]+))?)?$`)

func githubPackages(address string) string {
	m := githubPage.FindStringSubmatch(address)
	switch {
	case m == nil:
		return address
	case m[2] != "":
		return m[1] + "/releases/download/" + m[2]
	}
	return m[1] + latest
}

func (s Store) reposPath() string { return filepath.Join(s.State, "repos.json") }

func (s Store) readRepos() (repoFile, error) {
	f := repoFile{Version: 1}
	data, err := os.ReadFile(s.reposPath())
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil || json.Unmarshal(data, &f) != nil || f.Version != 1 {
		return f, errors.New("could not read the list of repositories")
	}
	for i, r := range f.Repos {
		if !validKey(r.Key) || r.URL == "" {
			return f, errors.New("could not read the list of repositories")
		}
		f.Repos[i].Builtin = false
	}
	return f, nil
}

func validKey(key string) bool {
	raw, err := hex.DecodeString(key)
	return err == nil && len(raw) == 32
}

// Repos lists Covey's own repository first, then the owner's in the order they were added.
func (s Store) Repos() ([]Repo, error) {
	f, err := s.readRepos()
	if err != nil {
		return nil, err
	}
	var out []Repo
	if s.Publisher != "" {
		out = append(out, Repo{URL: DefaultURL(), Name: "Covey", About: "Covey's own add-ons", Key: s.Publisher, Enabled: !f.BuiltinOff, Builtin: true})
	}
	return append(out, f.Repos...), nil
}

func (s Store) repo(address string) (Repo, error) {
	repos, err := s.Repos()
	if err != nil {
		return Repo{}, err
	}
	for _, r := range repos {
		if r.URL == address {
			return r, nil
		}
	}
	return Repo{}, errors.New("that repository is not on this device's list")
}

// changeRepos edits the saved list under the package store's lock.
func (s Store) changeRepos(edit func(*repoFile) error) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	f, err := s.readRepos()
	if err != nil {
		return err
	}
	if err = edit(&f); err != nil {
		return err
	}
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return fileutil.WriteAtomicSyncDir(s.reposPath(), data, 0600)
}

// parseAddress accepts http(s)://HOST/PATH with an optional #KEY. A repository on the internet
// needs HTTPS or its key, because its key is otherwise learned on the first visit.
func parseAddress(address string) (string, string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" {
		return "", "", errors.New("enter a web address such as https://example.com/covey")
	}
	key := strings.ToLower(u.Fragment)
	u.Fragment = ""
	if key != "" && !validKey(key) {
		return "", "", errors.New("the part after # must be the repository's key of 64 letters and digits")
	}
	if u.Scheme == "http" && key == "" && !nearby(u.Hostname()) {
		return "", "", errors.New("use an https address, or add the repository's key after #")
	}
	return githubPackages(strings.TrimRight(u.String(), "/")), key, nil
}

// nearby reports whether a host name is this computer or one on a private network.
func nearby(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip))
}

// OnThisDevice reports whether the repository is this computer, so a download uses no data.
func (r Repo) OnThisDevice() bool {
	u, err := url.Parse(r.URL)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// Look reads a repository without adding it. key pins it when the owner knows it already.
func (s Store) Look(ctx context.Context, address, key string) (Listing, error) {
	address, inAddress, err := parseAddress(address)
	if err != nil {
		return Listing{}, err
	}
	if key = strings.ToLower(key); key == "" {
		key = inAddress
	} else if !validKey(key) || inAddress != "" && inAddress != key {
		return Listing{}, errors.New("that is not the repository's key")
	}
	r := Repo{URL: address, Key: key, Enabled: true}
	data, err := r.fetch(ctx)
	if err != nil {
		return Listing{}, err
	}
	c, err := ReadCatalog(data, key)
	if err != nil {
		return Listing{}, err
	}
	r.Name, r.About, r.Key = c.Name, c.About, c.Key
	return Listing{Repo: r, Packages: s.usable(r, c), Seen: time.Now().UnixMilli()}, nil
}

// AddRepo trusts the key of the repository at address from now on.
func (s Store) AddRepo(ctx context.Context, address, key string) (Listing, error) {
	l, err := s.Look(ctx, address, key)
	if err != nil {
		return l, err
	}
	err = s.changeRepos(func(f *repoFile) error {
		if l.URL == DefaultURL() || l.URL == ownRepo+latest || slices.ContainsFunc(f.Repos, func(r Repo) bool { return r.URL == l.URL }) {
			return errors.New("this repository is already on the list")
		}
		f.Repos = append(f.Repos, l.Repo)
		return nil
	})
	return l, err
}

// TrustRepo puts a repository on the list with the key somebody checked before, as in a preset.
// It is not visited. One whose address is another computer's own is kept off.
func (s Store) TrustRepo(r Repo) error {
	address, inAddress, err := parseAddress(r.URL + "#" + r.Key)
	if err != nil {
		return err
	}
	if !plainText(r.Name, 60) || !plainText(r.About, 300) || r.Name == "" {
		return errors.New("invalid repository name")
	}
	r = Repo{URL: address, Key: inAddress, Name: r.Name, About: r.About, Enabled: !r.OnThisDevice()}
	return s.changeRepos(func(f *repoFile) error {
		for _, have := range f.Repos {
			if have.URL == r.URL && have.Key != r.Key {
				return fmt.Errorf("%s is on the list with another key", r.URL)
			}
			if have.URL == r.URL {
				return nil
			}
		}
		if r.URL != DefaultURL() {
			f.Repos = append(f.Repos, r)
		}
		return nil
	})
}

// SetRepo turns a repository on or off, or removes it. What was installed from it stays.
func (s Store) SetRepo(address, action string) error {
	r, err := s.repo(strings.TrimRight(address, "/"))
	if err != nil {
		return err
	}
	if r.Builtin && action == "remove" {
		return errors.New("Covey's own repository can only be turned off")
	}
	err = s.changeRepos(func(f *repoFile) error {
		if r.Builtin {
			f.BuiltinOff = action == "off"
			return nil
		}
		i := slices.IndexFunc(f.Repos, func(x Repo) bool { return x.URL == r.URL })
		if i < 0 {
			return errors.New("that repository is not on this device's list")
		}
		if action == "remove" {
			f.Repos = slices.Delete(f.Repos, i, i+1)
		} else {
			f.Repos[i].Enabled = action == "on"
		}
		return nil
	})
	if err == nil && action == "remove" {
		_ = os.Remove(s.cachePath(r))
	}
	return err
}

// client follows redirects to HTTPS, or anywhere on the web for a plain HTTP repository, which is
// safe because the key is pinned.
func (r Repo) client() *http.Client {
	c := socket.HTTPClient(0)
	plain := strings.HasPrefix(r.URL, "http:")
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" && !(plain && req.URL.Scheme == "http") {
			return errors.New("the repository sent an unsafe redirect")
		}
		return nil
	}
	return c
}

// errNotThere is a repository that answers but has no such file.
var errNotThere = errors.New("there is no Covey package list")

// open reads a file of the repository. Covey's own one has a folder for each version; for a
// version that was never published there, such as one built from source, it is the newest
// release. Every package says itself which Covey it is for.
func (r Repo) open(ctx context.Context, name string) (*http.Response, error) {
	res, err := r.openAt(ctx, r.URL, name)
	if r.Builtin && r.URL == DefaultURL() && errors.Is(err, errNotThere) {
		return r.openAt(ctx, ownRepo+latest, name)
	}
	return res, err
}

func (r Repo) openAt(ctx context.Context, folder, name string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, folder+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	res, err := r.client().Do(req)
	if err != nil {
		var dns *net.DNSError
		var op *net.OpError
		switch {
		case errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err):
			return nil, fmt.Errorf("%s did not answer in time", req.URL.Host)
		case errors.As(err, &dns) || errors.As(err, &op):
			return nil, fmt.Errorf("could not reach %s, check the internet connection", req.URL.Host)
		}
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("%w at %s", errNotThere, strings.TrimPrefix(strings.TrimPrefix(folder, "https://"), "http://"))
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%s takes no more requests from here for now, try again later", req.URL.Host)
	case res.StatusCode >= 500:
		return nil, fmt.Errorf("%s has a problem of its own (%s), try again later", req.URL.Host, res.Status)
	}
	return nil, fmt.Errorf("%s answered %s", req.URL.Host, res.Status)
}

func (r Repo) fetch(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := r.open(ctx, CatalogName)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, maxCatalog))
}

// usable keeps the offers a repository may make: only Covey's publisher offers Covey's own parts.
func (s Store) usable(r Repo, c Catalog) []Offer {
	out := []Offer{}
	for _, o := range c.Packages {
		if _, kind, ok := Split(o.ID); !ok || r.Key != s.Publisher && !IsPlugin(kind) || IsPlugin(kind) && !validPlugin(o.Manifest) {
			continue
		}
		o.Repo, o.Key = r.URL, r.Key
		out = append(out, o)
	}
	return out
}

func (s Store) cachePath(r Repo) string {
	return filepath.Join(s.State, "repo-lists", fmt.Sprintf("%016x", xxhash.Sum64String(r.Key+" "+r.URL)))
}

func (s Store) cached(r Repo) (Listing, bool) {
	l := Listing{Repo: r, Packages: []Offer{}}
	path := s.cachePath(r)
	data, err := os.ReadFile(path)
	if err != nil {
		return l, false
	}
	c, err := ReadCatalog(data, r.Key)
	if err != nil {
		return l, false
	}
	l.Packages = s.usable(r, c)
	if st, err := os.Stat(path); err == nil {
		l.Seen = st.ModTime().UnixMilli()
	}
	return l, true
}

// Listings returns every repository with its packages: the last seen lists, or with refresh what
// each one that is on says now. One that fails keeps its last list and names the problem.
func (s Store) Listings(ctx context.Context, refresh bool) ([]Listing, error) {
	repos, err := s.Repos()
	if err != nil {
		return nil, err
	}
	out := make([]Listing, len(repos))
	var wg sync.WaitGroup
	for i, r := range repos {
		out[i], _ = s.cached(r)
		if !refresh || !r.Enabled {
			continue
		}
		wg.Go(func() {
			data, err := r.fetch(ctx)
			var c Catalog
			if err == nil {
				c, err = ReadCatalog(data, r.Key)
			}
			if err != nil {
				out[i].Error = err.Error()
				return
			}
			out[i].Packages, out[i].Seen = s.usable(r, c), time.Now().UnixMilli()
			if err := os.MkdirAll(filepath.Dir(s.cachePath(r)), 0700); err == nil {
				_ = fileutil.WriteAtomic(s.cachePath(r), data, 0600)
			}
		})
	}
	wg.Wait()
	return out, nil
}

// Offers are the packages of all repositories that are on.
type Offers struct {
	All      []Offer
	Problems []error // repositories that could not be read
}

// Offers reads every repository that is on. It fails only when none could be read.
func (s Store) Offers(ctx context.Context) (Offers, error) {
	var out Offers
	listings, err := s.Listings(ctx, true)
	if err != nil {
		return out, err
	}
	read := 0
	for _, l := range listings {
		if !l.Enabled {
			continue
		}
		if l.Error != "" {
			out.Problems = append(out.Problems, fmt.Errorf("%s: %s", l.Name, l.Error))
			continue
		}
		read++
		out.All = append(out.All, l.Packages...)
	}
	if read > 0 {
		return out, nil
	}
	if len(out.Problems) == 0 {
		if s.Publisher == "" && len(listings) == 0 {
			return out, errNoPublisher
		}
		return out, errors.New("no repository is on")
	}
	return out, errors.Join(out.Problems...)
}

// Find returns the newest offer of a package signed with key; of equal ones the owner's own
// repositories come before Covey's, so a nearby copy is used.
func (o Offers) Find(id, key string) (Offer, bool) {
	var best Offer
	for _, x := range o.All {
		if x.ID == id && x.Key == key && (best.ID == "" || !Older(x.Version, best.Version)) {
			best = x
		}
	}
	return best, best.ID != ""
}

// FromThisDevice reports whether downloading o uses no data.
func (o Offer) FromThisDevice() bool { return Repo{URL: o.Repo}.OnThisDevice() }
