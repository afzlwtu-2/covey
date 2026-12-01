package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"devicebridge/protocol"
	"github.com/cespare/xxhash/v2"
)

// UpdateOffersFile records newer app versions that paired devices offered.
const UpdateOffersFile = "update-offers.json"

// UpdateOffer is shown to the owner, who decides whether to install it.
type UpdateOffer struct {
	PeerID  string `json:"peer_id"`
	Name    string `json:"name"`
	App     string `json:"app"`
	AppCode int64  `json:"app_code"`
	At      int64  `json:"at"`
}

var packageDigest struct {
	sync.Mutex
	key, sum string
}

// digestPackage returns the XXH64 of the package, cached by path, size and time.
func digestPackage(path string, info os.FileInfo) (string, error) {
	key := fmt.Sprintf("%s|%d|%d", path, info.Size(), info.ModTime().UnixNano())
	packageDigest.Lock()
	defer packageDigest.Unlock()
	if packageDigest.key == key {
		return packageDigest.sum, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := xxhash.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	packageDigest.key, packageDigest.sum = key, fmt.Sprintf("%016x", h.Sum64())
	return packageDigest.sum, nil
}

// updatePackage streams the installed APK to a paired device. The receiver
// verifies XXH64 after writing it, and Android verifies the signature before
// installing, so only a package signed like the installed app can replace it.
func (s *Server) updatePackage(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	if s.UpdatePackage == "" {
		fail(w, 404, "no_update_package")
		return
	}
	f, err := os.Open(s.UpdatePackage)
	if err != nil {
		fail(w, 404, "no_update_package")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fail(w, 404, "no_update_package")
		return
	}
	sum, err := digestPackage(s.UpdatePackage, info)
	if err != nil {
		fail(w, 500, "update_package_unreadable")
		return
	}
	sw := protocol.LocalSoftware()
	h := w.Header()
	h.Set("X-DeviceBridge-Version", "1")
	h.Set("Content-Type", "application/vnd.android.package-archive")
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	h.Set("X-DeviceBridge-XXH64", sum)
	h.Set("X-DeviceBridge-App-Version", sw.App)
	h.Set("X-DeviceBridge-App-Code", strconv.FormatInt(sw.AppCode, 10))
	w.WriteHeader(200)
	_, _ = io.Copy(w, f)
}

// updateOffer records that a paired device has a newer app to offer. Nothing
// is installed: the owner of this device chooses whether to update.
func (s *Server) updateOffer(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) || s.StateDir == "" {
		fail(w, 403, "unpaired_device")
		return
	}
	var req struct {
		App     string `json:"app"`
		AppCode int64  `json:"app_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.App == "" || len(req.App) > 32 || req.AppCode <= 0 {
		fail(w, 400, "invalid_update_offer")
		return
	}
	if local := protocol.LocalSoftware(); local.AppCode >= req.AppCode {
		fail(w, 409, "already_up_to_date")
		return
	}
	peer, err := s.Store.Peer(peerID(r))
	if err != nil {
		fail(w, 403, "unpaired_device")
		return
	}
	offer := UpdateOffer{PeerID: peer.ID, Name: peer.Name, App: req.App, AppCode: req.AppCode, At: time.Now().UnixMilli()}
	if err := EditUpdateOffers(s.StateDir, func(offers []UpdateOffer) []UpdateOffer {
		kept := offers[:0]
		for _, o := range offers {
			if o.PeerID != offer.PeerID {
				kept = append(kept, o)
			}
		}
		kept = append(kept, offer)
		sort.Slice(kept, func(i, j int) bool { return kept[i].At > kept[j].At })
		return kept[:min(len(kept), 16)]
	}); err != nil {
		fail(w, 500, "update_offer_failed")
		return
	}
	send(w, 200, map[string]bool{"offered": true})
}

var offersMu sync.Mutex

// ReadUpdateOffers lists pending offers, newest first.
func ReadUpdateOffers(stateDir string) []UpdateOffer {
	raw, err := os.ReadFile(filepath.Join(stateDir, UpdateOffersFile))
	if err != nil {
		return []UpdateOffer{}
	}
	var offers []UpdateOffer
	if json.Unmarshal(raw, &offers) != nil {
		return []UpdateOffer{}
	}
	return offers
}

// EditUpdateOffers rewrites the offer list atomically.
func EditUpdateOffers(stateDir string, edit func([]UpdateOffer) []UpdateOffer) error {
	offersMu.Lock()
	defer offersMu.Unlock()
	offers := edit(ReadUpdateOffers(stateDir))
	raw, err := json.Marshal(offers)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, "."+UpdateOffersFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(stateDir, UpdateOffersFile))
}
