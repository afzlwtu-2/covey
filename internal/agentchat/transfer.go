// Export and import of this device's agents: every seat with its profile's name, group and choices, and (with the PIN) the Agent Hub's credentials, in one file under a passphrase. An import only adds: what is here already stays. It also reads the seats in an old Covey's data folder.
package agentchat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"covey/internal/appbackup"
	"covey/internal/hubstore"
)

const (
	// AgentsExportSuffix ends the name of an exported file.
	AgentsExportSuffix = ".coveyagents"
	agentsExportV      = 1
	maxAgentsExport    = 256 << 20
	exportGrant        = "agents-export"
)

type agentsExport struct {
	Version     int              `json:"covey_agents"`
	Created     int64            `json:"created"`
	Device      string           `json:"device,omitempty"`
	Groups      []string         `json:"groups,omitempty"`
	Seats       []exportedSeat   `json:"seats"`
	Credentials []exportedSecret `json:"credentials,omitempty"`
}

type exportedSeat struct {
	Provider    string       `json:"provider"`
	Account     string       `json:"account"`
	SeatID      string       `json:"seat_id,omitempty"`
	Credential  string       `json:"credential,omitempty"` // the file's format name
	Credentials []byte       `json:"credentials"`
	Prefs       AccountPrefs `json:"prefs,omitzero"`
}

type exportedSecret struct {
	Entry hubstore.Entry `json:"entry"`
	Value []byte         `json:"value"`
}

// AgentsExportRequest writes a file into Folder. Secrets adds the credentials. The PIN is
// needed whenever this device has a credential store: the file holds live sign-ins.
type AgentsExportRequest struct {
	Folder     string `json:"folder"`
	Passphrase string `json:"passphrase"`
	PIN        string `json:"pin,omitempty"`
	Secrets    bool   `json:"secrets,omitempty"`
}

// AgentsImportRequest reads an exported file, or an old Covey's data folder (no passphrase).
type AgentsImportRequest struct {
	Path       string `json:"path"`
	Passphrase string `json:"passphrase,omitempty"`
}

// AgentsTransfer says what an export or import did. Names are agent/account.
type AgentsTransfer struct {
	Path        string   `json:"path,omitempty"`
	Seats       []string `json:"seats"`
	Skipped     []string `json:"skipped"` // agent/account: why
	Credentials int      `json:"credentials"`
	// Kept counts credentials of the file whose name is here already.
	Kept int `json:"kept,omitempty"`
	// NeedsStore: the file has credentials, and this device has no store (no PIN) yet.
	NeedsStore bool `json:"needs_store,omitempty"`
}

// ownSeats reads every seat whose sign-in is on this device now, borrowed ones too.
func (m *Manager) ownSeats() (seats []exportedSeat, skipped []string) {
	metas, prefs := m.seatMetas(), m.Settings().Accounts
	add := func(provider, name, account, file, path string) {
		meta := metas[leaseKey(provider, name)]
		s := exportedSeat{Provider: provider, SeatID: meta.ID, Credential: file, Prefs: prefs[accountKey(provider, name)],
			Account: firstNonEmpty(meta.Account, account)}
		if s.Prefs == (AccountPrefs{}) {
			s.Prefs = prefs[accountKey(provider, s.Account)]
		}
		if hp, ok := m.cachedHubProfile(provider, s.Account); ok { // the Hub's choices win
			s.Prefs.Group = firstNonEmpty(hp.Group, s.Prefs.Group)
			if hp.Warmup != nil {
				s.Prefs.Warmup = hp.Warmup
			}
		}
		label := provider + "/" + s.Account
		raw, err := readLoanCredential(path)
		if errors.Is(err, os.ErrNotExist) {
			skipped = append(skipped, label+": it is on another device now")
			return
		}
		data, ok := raw, false
		if err == nil {
			data, ok = cleanLoanCredential(provider, file, raw)
		}
		if !ok {
			skipped = append(skipped, label+": it is signed out")
			return
		}
		s.Credentials = data
		seats = append(seats, s)
	}
	for _, provider := range movableProviders {
		for _, name := range m.coveySignins(provider) {
			dir := m.agyKeyringFile(name)
			if provider != "agy" {
				dir = m.signinDir(provider, name)
			}
			file := firstNonEmpty(m.selectedLoanFile(provider, dir), qwenOAuthFile)
			path, _ := ownerLoanPaths(provider, dir, file)
			add(provider, name, name, file, path)
		}
		for _, b := range m.heldBorrows(provider) {
			if b.Ready {
				add(provider, b.Local, borrowLabel(b.Name), b.credential(), filepath.Join(m.heldBorrowDir(b), b.credential()))
			}
		}
	}
	return seats, skipped
}

// ExportAgents writes this device's seats, and on request its credentials, to one file.
func (m *Manager) ExportAgents(req AgentsExportRequest) (AgentsTransfer, error) {
	res := AgentsTransfer{Seats: []string{}, Skipped: []string{}}
	if !filepath.IsAbs(req.Folder) || !isDir(req.Folder) {
		return res, fmt.Errorf("%w: choose a folder on this device", ErrBadRequest)
	}
	if len([]rune(req.Passphrase)) < appbackup.MinPassphase {
		return res, fmt.Errorf("%w: use a passphrase of at least %d characters", ErrBadRequest, appbackup.MinPassphase)
	}
	st := m.Secrets()
	if req.Secrets && !st.Exists() {
		return res, fmt.Errorf("%w: this device has no stored credentials", ErrBadRequest)
	}
	if st.Exists() {
		if err := st.Unlock(req.PIN, exportGrant, time.Now().Add(time.Minute)); err != nil {
			return res, err
		}
		defer st.Revoke(exportGrant)
	}
	out := agentsExport{Version: agentsExportV, Created: time.Now().Unix(), Device: m.deviceNameSelf(), Groups: m.ProfileGroups()}
	out.Seats, res.Skipped = m.ownSeats()
	for _, s := range out.Seats {
		res.Seats = append(res.Seats, s.Provider+"/"+s.Account)
	}
	if req.Secrets {
		list, err := st.List()
		if err != nil {
			return res, err
		}
		for _, e := range list {
			_, v, err := st.Value(e.Name)
			if err != nil {
				return res, fmt.Errorf("%s: %w", e.Name, err)
			}
			out.Credentials = append(out.Credentials, exportedSecret{Entry: e, Value: v})
		}
		res.Credentials = len(out.Credentials)
	}
	if len(out.Seats)+len(out.Credentials) == 0 {
		return res, fmt.Errorf("%w: there is nothing to export here", ErrBadRequest)
	}
	plain, err := json.Marshal(out)
	if err != nil {
		return res, err
	}
	defer clear(plain)
	sealed, err := appbackup.SealBytes(plain, req.Passphrase)
	if err != nil {
		return res, err
	}
	res.Path = filepath.Join(req.Folder, "covey-agents-"+time.Now().UTC().Format("20060102T150405Z")+AgentsExportSuffix)
	f, err := os.OpenFile(res.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return res, err
	}
	_, err = f.Write(sealed)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(res.Path)
		return res, err
	}
	if st.Exists() {
		st.Log(hubstore.Activity{Action: "export", Detail: fmt.Sprintf("%d seats, %d credentials", len(res.Seats), res.Credentials)})
	}
	return res, nil
}

// oldAgents reads the seats of every Covey data folder in root (itself or up to three levels
// down). Copies that were parked while another device had the seat are out of date and left out.
func (m *Manager) oldAgents(root string) (agentsExport, []string, error) {
	out := agentsExport{Version: agentsExportV}
	var skipped []string
	found := false
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if isDir(filepath.Join(path, "agentchat")) {
			found = true
			if path == filepath.Clean(m.State) {
				return filepath.SkipDir
			}
			old := &Manager{State: path, Launcher: m.Launcher}
			seats, skip := old.ownSeats()
			out.Seats = append(out.Seats, seats...)
			skipped = append(skipped, skip...)
			out.Groups = append(out.Groups, old.Settings().ProfileGroups...)
			return filepath.SkipDir
		}
		if rel, _ := filepath.Rel(root, path); rel != "." && strings.Count(rel, "/") >= 2 {
			return filepath.SkipDir
		}
		return nil
	})
	if err == nil && !found {
		err = fmt.Errorf("%w: there is no Covey data in this folder", ErrBadRequest)
	}
	// The same seat may be live in one folder and away in another.
	skipped = slices.DeleteFunc(skipped, func(line string) bool {
		label, _, _ := strings.Cut(line, ": ")
		return slices.ContainsFunc(out.Seats, func(s exportedSeat) bool { return s.Provider+"/"+s.Account == label })
	})
	return out, skipped, err
}

// ImportAgents adds the seats, groups and credentials of an exported file or an old folder.
func (m *Manager) ImportAgents(req AgentsImportRequest) (AgentsTransfer, error) {
	res := AgentsTransfer{Seats: []string{}, Skipped: []string{}}
	info, err := os.Stat(req.Path)
	if err != nil || !filepath.IsAbs(req.Path) {
		return res, fmt.Errorf("%w: choose a file or folder on this device", ErrBadRequest)
	}
	var in agentsExport
	if info.IsDir() {
		var skipped []string
		if in, skipped, err = m.oldAgents(filepath.Clean(req.Path)); err != nil {
			return res, err
		}
		res.Skipped = append(res.Skipped, skipped...)
	} else {
		if info.Size() > maxAgentsExport {
			return res, fmt.Errorf("%w: this file is too large", ErrBadRequest)
		}
		sealed, err := os.ReadFile(req.Path)
		if err != nil {
			return res, err
		}
		plain, err := appbackup.OpenBytes(sealed, req.Passphrase)
		if errors.Is(err, appbackup.ErrWrongPassphrase) {
			return res, fmt.Errorf("%w: wrong passphrase, or the file is damaged", ErrBadRequest)
		}
		if err == nil {
			err = json.Unmarshal(plain, &in)
			clear(plain)
		}
		if err != nil || in.Version == 0 {
			return res, fmt.Errorf("%w: this is not an export of Covey agents", ErrBadRequest)
		}
		if in.Version > agentsExportV {
			return res, fmt.Errorf("%w: this file needs a newer Covey", ErrBadRequest)
		}
	}
	for _, s := range in.Seats {
		label := s.Provider + "/" + s.Account
		why, err := m.addSeat(s)
		if err != nil {
			return res, fmt.Errorf("%s: %w", label, err)
		}
		if why != "" {
			res.Skipped = append(res.Skipped, label+": "+why)
			continue
		}
		res.Seats = append(res.Seats, label)
	}
	if len(in.Groups) > 0 {
		if _, err := m.SaveProfileGroups(append(m.ProfileGroups(), in.Groups...)); err != nil {
			return res, err
		}
	}
	if err := m.addCredentials(in.Credentials, &res); err != nil {
		return res, err
	}
	m.notifyTokenWatch()
	m.wakeKeeper()
	return res, nil
}

// addSeat installs one seat as this device's own sign-in; why says why it was left out.
func (m *Manager) addSeat(s exportedSeat) (why string, err error) {
	file := loanFilename(s.Provider, s.Credential)
	if !slices.Contains(movableProviders, s.Provider) || file == "" || !validLoanCredential(s.Provider, file, s.Credentials) {
		return "it holds no sign-in this Covey knows", nil
	}
	m.borrowActionMu.Lock()
	defer m.borrowActionMu.Unlock()
	here, _ := m.ownSeats()
	if slices.ContainsFunc(here, func(h exportedSeat) bool {
		return h.Provider == s.Provider && bytes.Equal(h.Credentials, s.Credentials)
	}) {
		return "it is here already", nil
	}
	id := s.SeatID
	for key, meta := range m.seatMetas() {
		if id == "" || meta.ID != id || !strings.HasPrefix(key, s.Provider+"/") {
			continue
		}
		if name := strings.TrimPrefix(key, s.Provider+"/"); m.isCoveySignin(s.Provider, name) || m.borrowed(s.Provider, name) != nil {
			return "it is here already", nil
		}
	}
	if !loanID(id) || m.seatDeleted(id) {
		id = "" // the owner brings a deleted seat back on purpose: it gets a new ID
	}
	name := s.Account
	if !loginNameRE.MatchString(name) || m.seatNameTaken(s.Provider, name) {
		if name, err = m.nextSeatName(s.Provider, s.Account); err != nil {
			return "", err
		}
	}
	path := m.agyKeyringFile(name)
	if s.Provider != "agy" {
		path = filepath.Join(m.signinDir(s.Provider, name), file)
	}
	if err := storeBorrowFile(path, s.Credentials); err != nil {
		return "", err
	}
	if s.Provider == "qwen" {
		if err := m.initializeQwenLoan(m.signinDir("qwen", name), file); err != nil {
			return "", err
		}
	}
	if err := m.setSeat(s.Provider, name, seatMeta{Account: s.Account, ID: id}); err != nil {
		return "", err
	}
	if s.Prefs == (AccountPrefs{}) {
		return "", nil
	}
	set := m.Settings()
	if set.Accounts == nil {
		set.Accounts = map[string]AccountPrefs{}
	}
	set.Accounts[accountKey(s.Provider, name)] = s.Prefs
	if err := m.SaveSettings(set); err != nil || s.Prefs.Group == "" {
		return "", err
	}
	_, _, err = m.SetAccountGroup(s.Provider, name, s.Prefs.Group)
	return "", err
}

func (m *Manager) addCredentials(list []exportedSecret, res *AgentsTransfer) error {
	if len(list) == 0 {
		return nil
	}
	st := m.Secrets()
	if !st.Exists() {
		res.NeedsStore = true
		return nil
	}
	for _, c := range list {
		if _, err := st.Find(c.Entry.Name); err == nil {
			res.Kept++
			continue
		} else if !errors.Is(err, hubstore.ErrNotFound) {
			return err
		}
		if _, err := st.Put(c.Entry, c.Value); err != nil {
			return fmt.Errorf("%s: %w", c.Entry.Name, err)
		}
		res.Credentials++
	}
	if res.Credentials > 0 {
		st.Log(hubstore.Activity{Action: "import", Detail: fmt.Sprintf("%d credentials", res.Credentials)})
		m.kickServerSync()
	}
	return nil
}

func (m *Manager) transferRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+Prefix+"/agents/export", func(w http.ResponseWriter, r *http.Request) {
		var req AgentsExportRequest
		if !decode(w, r, &req) {
			return
		}
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		res, err := m.ExportAgents(req)
		reply(w, res, err)
	})
	mux.HandleFunc("POST "+Prefix+"/agents/import", func(w http.ResponseWriter, r *http.Request) {
		var req AgentsImportRequest
		if !decode(w, r, &req) {
			return
		}
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		res, err := m.ImportAgents(req)
		reply(w, res, err)
	})
}
