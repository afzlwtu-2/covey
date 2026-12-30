// A repository's signed package list and bounded downloads of the packages in it.
package addonpack

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
)

// CatalogName is the signed package list beside the packages in a repository.
const CatalogName = "covey-packages.list"

const (
	catalogMagic = "CoveyCatalog1\n"
	maxCatalog   = 1 << 20
)

// Offer is one downloadable package.
type Offer struct {
	Manifest
	Packed int64 `json:"packed"` // download size
	// Repo and Key say which repository it came from. They are filled in here, never read from a list.
	Repo string `json:"repo,omitempty"`
	Key  string `json:"key,omitempty"`
}

// Catalog lists what a repository holds and says who signed it.
type Catalog struct {
	Version  int     `json:"version"`
	Name     string  `json:"name"`
	About    string  `json:"about,omitempty"`
	Key      string  `json:"key"`
	Packages []Offer `json:"packages"`
}

// SignCatalog lists signed packages for a repository.
func SignCatalog(name, about string, offers []Offer, key ed25519.PrivateKey) ([]byte, error) {
	c := Catalog{Version: 1, Name: name, About: about, Packages: offers, Key: hex.EncodeToString(key.Public().(ed25519.PublicKey))}
	if !c.valid() {
		return nil, errors.New("a repository needs a name of up to 60 characters and plain text")
	}
	body, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	data := append([]byte(catalogMagic), body...)
	return append(data, ed25519.Sign(key, data)...), nil
}

func (c Catalog) valid() bool {
	return c.Version == 1 && c.Name != "" && plainText(c.Name, 60) && plainText(c.About, 300)
}

// plainText refuses text that could change what a terminal or screen shows around it.
func plainText(s string, limit int) bool {
	return len([]rune(s)) <= limit && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r)
	})
}

// ReadCatalog authenticates a repository's list. Without a pinned key it accepts the key the list
// names, which only says that the list was not changed since that key's owner signed it.
func ReadCatalog(data []byte, pinned string) (Catalog, error) {
	var c Catalog
	n := len(data) - ed25519.SignatureSize
	if n < len(catalogMagic) || !strings.HasPrefix(string(data[:n]), catalogMagic) {
		return c, errors.New("there is no Covey package list at this address")
	}
	parsed := json.Unmarshal(data[len(catalogMagic):n], &c) == nil && c.valid()
	trusted := pinned
	if trusted == "" {
		trusted = c.Key
	}
	key, err := hex.DecodeString(trusted)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return Catalog{}, errNoPublisher
	}
	if !ed25519.Verify(key, data[:n], data[n:]) {
		if pinned != "" && parsed && c.Key != pinned {
			return Catalog{}, errors.New("this repository is signed with another key than the one you trusted")
		}
		return Catalog{}, errors.New("the repository's package list was changed or is damaged")
	}
	if !parsed || c.Key != trusted {
		return Catalog{}, errors.New("the repository's package list needs a newer Covey")
	}
	return c, nil
}

var errNoPublisher = errors.New("this build has no package signing key")

// stalled ends a download that has sent nothing for a minute.
const stalled = time.Minute

// Download installs one offered package and reports progress in bytes. A package already
// installed in this version stays as it is.
func (s Store) Download(ctx context.Context, o Offer, progress func(done, total int64)) error {
	if entries, err := s.List(); err == nil && entries[o.ID].XXH64 == o.XXH64 && !Older(entries[o.ID].Version, o.Version) {
		if _, err = s.Resolve(o.ID); err == nil {
			return nil
		}
	} else if err == nil && Older(o.Version, entries[o.ID].Version) {
		return errors.New("the repository has an older version than the installed one")
	}
	path, err := s.Fetch(ctx, o, s.State, progress)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	_, err = s.Change("install", path)
	return err
}

// Fetch downloads one offered package, also of another kind of device, checks that it is the
// signed one the repository listed and leaves the file in dir.
func (s Store) Fetch(ctx context.Context, o Offer, dir string, progress func(done, total int64)) (path string, err error) {
	repo, err := s.repo(o.Repo)
	if err != nil {
		return "", err
	}
	if o.Packed <= 0 || o.Packed > MaxPacked {
		return "", errors.New("invalid package size")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	res, err := repo.open(ctx, o.ID+Extension)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	out, err := os.CreateTemp(dir, ".package-*"+Extension)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(out.Name())
		}
	}()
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
			return "", errors.New("the download stopped before it was complete")
		}
		return "", err
	}
	if n != o.Packed {
		return "", errors.New("the download was incomplete")
	}
	return out.Name(), expect(out.Name(), o)
}

// expect refuses a correctly signed package that is not the listed one, such as an earlier version.
func expect(path string, o Offer) error {
	data, err := readPack(path)
	if err != nil {
		return err
	}
	m, err := ReadManifest(data, o.Key)
	if err == nil && m != o.Manifest {
		err = errors.New("the repository sent another package than it lists")
	}
	return err
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }
