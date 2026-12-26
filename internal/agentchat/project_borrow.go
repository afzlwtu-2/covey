// Checks out projects over the paired LAN and returns verified changes to their owner.
package agentchat

import (
	"bytes"
	"context"
	"covey/internal/hubstore"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"covey/internal/filesproviders"
	"covey/internal/projectsync"
	"covey/internal/transfer"

	"github.com/cespare/xxhash/v2"
)

const projectAPI = Prefix + "/projects"
const projectFrameLimit = 4 << 20

type projectItem struct {
	Name           string `json:"name,omitempty"`
	Relative       string `json:"relative"`
	HomeRelative   string `json:"home_relative,omitempty"`
	Path           string `json:"path,omitempty"`
	Workspace      string `json:"workspace,omitempty"`
	IsWorkspace    bool   `json:"is_workspace,omitempty"`
	HasGitignore   bool   `json:"has_gitignore,omitempty"`
	HasGit         bool   `json:"has_git,omitempty"`
	IsSubproject   bool   `json:"is_subproject,omitempty"`
	ParentRelative string `json:"parent_relative,omitempty"`
	Peer           string `json:"peer,omitempty"`
	PeerName       string `json:"peer_name,omitempty"`
	LentTo         string `json:"lent_to,omitempty"`
	ID             string `json:"id,omitempty"`
	Status         string `json:"status,omitempty"`
	Secrets        string `json:"secrets_dir,omitempty"`
	BorrowedAt     int64  `json:"borrowed_at,omitempty"`
}

type projectCheckout struct {
	projectItem
	SecretFiles []string             `json:"secret_files,omitempty"`
	Options     ProjectBorrowOptions `json:"options,omitempty"`
}

type projectLoan struct {
	projectCheckout
	Base          projectSnapshot `json:"base"`
	Device        uint64          `json:"device"`
	Inode         uint64          `json:"inode"`
	ReturnedXXH64 uint64          `json:"returned_xxh64,omitempty"`
}

func (m *Manager) projectLocalFile(id string) string {
	return filepath.Join(m.State, "agentchat", "projects", "local", id+".json")
}

func (m *Manager) projectOwnerFile(id string) string {
	return filepath.Join(m.State, "agentchat", "projects", "owner", id+".json")
}

func (m *Manager) projectWorkRoot() string {
	return filepath.Join(m.home(), "@Projects", ".covey-borrowed")
}

func (m *Manager) projectList(local bool) []projectItem {
	items, _ := m.projectCatalog(local)
	return items
}

// projectCatalog walks ~/@Projects discovering:
//   - @ folders directly in ~/@Projects as Workspaces, and @ folders directly in a workspace
//     as subworkspaces (an @ folder anywhere else is a plain folder)
//   - directories with .gitignore as borrowable Projects (nested .gitignore dirs under a
//     project root are tagged is_subproject so monorepos stay uncluttered)
//   - directories with .git or common language manifests (even without .gitignore yet)
//   - active lent locks and (when local is true) locally borrowed checkouts.
func (m *Manager) projectCatalog(local bool) ([]projectItem, []string) {
	result := []projectItem{}
	wsSeen := map[string]bool{}
	workspaces := []string{}
	addWS := func(name string) {
		if name != "" && !wsSeen[name] {
			wsSeen[name] = true
			workspaces = append(workspaces, name)
		}
	}

	lentByPath := map[string]projectLoan{}
	for _, loan := range m.ownerProjectLoans() {
		if loan.Status == "lent" {
			if p := m.loanOwnerPath(loan); p != "" {
				lentByPath[filepath.Clean(p)] = loan
			}
		}
	}

	visited := 0
	// scan walks one workspace root. ~/@Projects keeps paths relative to it; an extra root the
	// owner added (~/@Teresol) is itself a workspace, and its items carry home-relative paths
	// (Relative and HomeRelative) so borrowing finds them.
	scan := func(base, prefix string) {
		full := func(relative string) string {
			if prefix == "" {
				return relative
			}
			return path.Join(prefix, relative)
		}
		// wsLevel is 1 inside a workspace and 2 inside a subworkspace (0 outside both).
		var walk func(relative string, depth int, activeWS string, wsDepth, wsLevel int, parentProj string)
		walk = func(relative string, depth int, activeWS string, wsDepth, wsLevel int, parentProj string) {
			if depth > 4 || len(result) >= 400 || visited >= 3500 {
				return
			}
			visited++
			dir := base
			if relative != "" {
				dir = filepath.Join(base, filepath.FromSlash(relative))
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return
			}
			nextWS := activeWS
			nextWSDepth := wsDepth
			nextWSLevel := wsLevel
			nextParent := parentProj
			emittedSelf := false
			beforeChildren := len(result)
			var baseName string
			if relative != "" {
				baseName = path.Base(relative)
				// Workspaces are the @ folders directly in ~/@Projects (an added root is one
				// itself); subworkspaces are the @ folders directly in a workspace. Any other @
				// folder (gymfi/@BE) is a plain folder.
				isAt := strings.HasPrefix(baseName, "@") && len(baseName) > 1
				isWs := isAt && ((prefix == "" && depth == 1) ||
					(wsLevel == 1 && depth == wsDepth+1 && parentProj == ""))
				hasGitignore := false
				hasGit := false
				hasManifest := false
				for _, e := range entries {
					name := e.Name()
					switch name {
					case ".gitignore":
						if !e.IsDir() {
							hasGitignore = true
						}
					case ".git":
						hasGit = true
					case "go.mod", "package.json", "Cargo.toml", "pubspec.yaml", "pom.xml",
						"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
						"pyproject.toml", "PROGRESS.md", "AGENTS.md":
						hasManifest = true
					}
				}

				ws := activeWS
				if isWs {
					ws = full(relative)
					addWS(ws)
					nextWS = ws
					nextWSDepth = depth
					nextWSLevel = wsLevel + 1
					nextParent = ""
				}

				isProject := hasGitignore || hasGit || hasManifest
				directAtChild := wsDepth >= 0 && depth == wsDepth+1
				if isWs || isProject || directAtChild {
					if ws != "" {
						addWS(ws)
					}
					item := projectItem{
						Name:           baseName,
						Relative:       full(relative),
						Path:           dir,
						Workspace:      ws,
						IsWorkspace:    isWs,
						HasGitignore:   hasGitignore,
						HasGit:         hasGit,
						IsSubproject:   !isWs && parentProj != "",
						ParentRelative: parentProj,
					}
					if prefix != "" {
						item.HomeRelative = item.Relative
					}
					if loan, ok := lentByPath[filepath.Clean(dir)]; ok {
						item.Status = "lent"
						item.ID = loan.ID
						item.Peer = loan.Peer
						item.LentTo = firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer), loan.Peer)
					}
					result = append(result, item)
					emittedSelf = true
				}
				if !isWs && hasGitignore && parentProj == "" {
					nextParent = full(relative)
				}
			}
			for _, e := range entries {
				if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(name, ".") || omitProjectEntry(name, true) {
					continue
				}
				childRel := name
				if relative != "" {
					childRel = relative + "/" + name
				}
				walk(childRel, depth+1, nextWS, nextWSDepth, nextWSLevel, nextParent)
			}
			// Top-level plain folders inside ~/@Projects with no nested projects/workspaces are
			// still surfaced as directories so nothing in ~/@Projects disappears silently.
			if relative != "" && depth == 1 && !emittedSelf && len(result) == beforeChildren {
				item := projectItem{
					Name:     baseName,
					Relative: full(relative),
					Path:     dir,
				}
				if prefix != "" {
					item.HomeRelative = item.Relative
					item.Workspace = prefix
				}
				if loan, ok := lentByPath[filepath.Clean(dir)]; ok {
					item.Status = "lent"
					item.ID = loan.ID
					item.Peer = loan.Peer
					item.LentTo = firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer), loan.Peer)
				}
				result = append(result, item)
			}
		}
		if info, err := os.Lstat(base); err == nil && info.IsDir() {
			if prefix == "" {
				walk("", 0, "", -1, 0, "")
			} else {
				addWS(prefix)
				walk("", 0, prefix, 0, 1, "")
			}
		}
	}
	scan(filepath.Join(m.home(), "@Projects"), "")
	for _, root := range m.WorkspaceRoots()[1:] {
		scan(filepath.Join(m.home(), filepath.FromSlash(root)), root)
	}
	slices.SortFunc(workspaces, func(a, b string) int {
		aAt := strings.HasPrefix(path.Base(a), "@")
		bAt := strings.HasPrefix(path.Base(b), "@")
		if aAt != bAt {
			if aAt {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	if local {
		for _, l := range m.localProjectLoans() {
			it := l.projectItem
			if it.Name == "" {
				it.Name = path.Base(firstNonEmpty(it.Relative, it.Path))
			}
			if it.PeerName == "" && it.Peer != "" {
				it.PeerName = m.deviceName(it.Peer)
			}
			result = append(result, it)
		}
	}
	return result, workspaces
}

func (m *Manager) localProjectLoans() []projectLoan {
	return m.readProjectLoansDir(filepath.Dir(m.projectLocalFile("")))
}

func (m *Manager) ownerProjectLoans() []projectLoan {
	return m.readProjectLoansDir(filepath.Dir(m.projectOwnerFile("")))
}

func (m *Manager) readProjectLoansDir(dir string) []projectLoan {
	var result []projectLoan
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !loanID(id) {
			continue
		}
		var loan projectLoan
		readJSON(filepath.Join(dir, id+".json"), &loan)
		if loan.ID == id {
			result = append(result, loan)
		}
	}
	return result
}

func (m *Manager) loanOwnerPath(loan projectLoan) string {
	if loan.HomeRelative != "" {
		return filepath.Clean(filepath.Join(m.home(), filepath.FromSlash(loan.HomeRelative)))
	}
	if loan.Relative != "" {
		return filepath.Clean(filepath.Join(m.home(), "@Projects", filepath.FromSlash(loan.Relative)))
	}
	return ""
}

func sameOrUnderFolder(cwd, folder string) bool {
	if cwd == "" || folder == "" {
		return false
	}
	a, b := filepath.Clean(cwd), filepath.Clean(folder)
	if a == b || strings.HasPrefix(a, b+string(os.PathSeparator)) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA == nil && errB == nil {
		return ra == rb || strings.HasPrefix(ra, rb+string(os.PathSeparator))
	}
	return false
}

// folderLentTo returns the active owner loan locking cwd (or any ancestor folder), if any.
func (m *Manager) folderLentTo(cwd string) *projectLoan {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	for _, loan := range m.ownerProjectLoans() {
		if loan.Status != "lent" {
			continue
		}
		ownerDir := m.loanOwnerPath(loan)
		if sameOrUnderFolder(cwd, ownerDir) {
			cp := loan
			if cp.PeerName == "" {
				cp.PeerName = m.deviceName(cp.Peer)
			}
			return &cp
		}
	}
	return nil
}

func (m *Manager) folderLoanState(dir string) ProjectLoanState {
	if loan := m.folderLentTo(dir); loan != nil {
		return ProjectLoanState{
			ID:         loan.ID,
			Status:     "lent",
			Relative:   firstNonEmpty(loan.HomeRelative, loan.Relative),
			Path:       m.loanOwnerPath(*loan),
			Peer:       loan.Peer,
			PeerName:   firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer)),
			BorrowedAt: loan.BorrowedAt,
			Options:    loan.Options,
		}
	}
	for _, loan := range m.localProjectLoans() {
		if loan.Status == "returned" {
			continue
		}
		if sameOrUnderFolder(dir, loan.Path) {
			return ProjectLoanState{
				ID:         loan.ID,
				Status:     loan.Status,
				Relative:   firstNonEmpty(loan.HomeRelative, loan.Relative),
				Path:       loan.Path,
				Peer:       loan.Peer,
				PeerName:   firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer)),
				SecretsDir: loan.Secrets,
				BorrowedAt: loan.BorrowedAt,
				Options:    loan.Options,
			}
		}
	}
	return ProjectLoanState{Status: "none"}
}

func (m *Manager) projectLoansSummary() []ProjectLoanState {
	out := []ProjectLoanState{}
	for _, loan := range m.ownerProjectLoans() {
		if loan.Status != "lent" {
			continue
		}
		out = append(out, ProjectLoanState{
			ID:         loan.ID,
			Status:     "lent",
			Relative:   firstNonEmpty(loan.HomeRelative, loan.Relative),
			Path:       m.loanOwnerPath(loan),
			Peer:       loan.Peer,
			PeerName:   firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer)),
			BorrowedAt: loan.BorrowedAt,
			Options:    loan.Options,
		})
	}
	for _, loan := range m.localProjectLoans() {
		if loan.Status == "returned" {
			continue
		}
		out = append(out, ProjectLoanState{
			ID:         loan.ID,
			Status:     loan.Status,
			Relative:   firstNonEmpty(loan.HomeRelative, loan.Relative),
			Path:       loan.Path,
			Peer:       loan.Peer,
			PeerName:   firstNonEmpty(loan.PeerName, m.deviceName(loan.Peer)),
			SecretsDir: loan.Secrets,
			BorrowedAt: loan.BorrowedAt,
			Options:    loan.Options,
		})
	}
	return out
}

func (m *Manager) forceUnlockOwnerLoan(id string) error {
	if !loanID(id) {
		return ErrBadRequest
	}
	m.projectLendMu.Lock()
	defer m.projectLendMu.Unlock()
	file := m.projectOwnerFile(id)
	var loan projectLoan
	readJSON(file, &loan)
	if loan.ID != id {
		return fmt.Errorf("%w: loan not found", ErrBadRequest)
	}
	loan.Status = "returned"
	return storeBorrowRecord(file, loan)
}

func (m *Manager) openCheckoutSource(req projectCheckout) (*os.File, error) {
	if req.HomeRelative != "" {
		return openProjectAt(m.home(), req.HomeRelative)
	}
	return openProject(m.home(), req.Relative)
}

func (m *Manager) projectExternalRefs(refs []string) (map[string][]byte, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > 8 {
		return nil, fmt.Errorf("%w: too many external files selected", ErrBadRequest)
	}
	home, err := filepath.EvalSymlinks(m.home())
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(refs))
	remaining := int64(2 << 20)
	for _, raw := range refs {
		resolved, err := filepath.EvalSymlinks(filepath.Clean(raw))
		if err != nil || !strings.HasPrefix(resolved, home+string(os.PathSeparator)) {
			return nil, fmt.Errorf("external credential file %s must be a readable file inside home", filepath.Base(raw))
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			return nil, fmt.Errorf("cannot read external credential file %s", filepath.Base(raw))
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(data))
		key := "external/" + filepath.Base(resolved)
		out[key] = data
	}
	return out, nil
}

func validSecretSelection(paths []string) bool {
	if len(paths) > 24 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" || p == "." || len(p) > 220 || filesproviders.ValidPath(p) != nil || seen[p] {
			return false
		}
		seen[p] = true
	}
	return true
}

// projectSecrets reads the credentials a loan carries: from the Agent Hub's credential store
// (which must be unlocked on this device), or, on a device not migrated yet, from the
// plaintext folder ~/.config/agent-secrets.
func (m *Manager) projectSecrets(names []string) (map[string][]byte, error) {
	secrets := make(map[string][]byte, len(names))
	remaining := int64(512 << 10)
	take := func(name string, data []byte) error {
		if int64(len(data)) > remaining {
			return errors.New("selected credential files exceed 512 KiB")
		}
		remaining -= int64(len(data))
		secrets[name] = data
		return nil
	}
	var plain []string
	st := m.Secrets()
	for _, name := range names {
		if _, err := st.Find(name); err != nil {
			plain = append(plain, name)
			continue
		}
		if !st.Allowed("") {
			return nil, fmt.Errorf("credential %s is in the Agent Hub, which is locked on this device: unlock it in Agent Hub → Credentials", name)
		}
		_, v, err := st.Value(name)
		if err != nil {
			return nil, fmt.Errorf("cannot read credential %s: %w", name, err)
		}
		if err := take(name, v); err != nil {
			return nil, err
		}
		st.Log(hubstore.Activity{Action: "read", Name: name, Detail: "project loan"})
	}
	if len(plain) == 0 {
		return secrets, nil
	}
	config, err := filepath.EvalSymlinks(filepath.Join(m.home(), ".config"))
	if err != nil {
		return nil, fmt.Errorf("credential %s is not in the Agent Hub", plain[0])
	}
	root, err := os.OpenRoot(config)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, name := range plain {
		resolved, err := filepath.EvalSymlinks(filepath.Join(config, "agent-secrets", name))
		if err != nil {
			return nil, fmt.Errorf("credential %s is not in the Agent Hub", name)
		}
		relative, err := filepath.Rel(config, resolved)
		if err != nil || relative == "." || filesproviders.ValidPath(relative) != nil {
			return nil, fmt.Errorf("credential file %s points outside ~/.config", name)
		}
		info, err := root.Stat(relative)
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			return nil, fmt.Errorf("cannot borrow selected credential file %s", name)
		}
		f, err := root.Open(relative)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, remaining+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		if err := take(name, data); err != nil {
			return nil, err
		}
	}
	return secrets, nil
}

func folderIdentity(dir *os.File) (device, inode uint64) {
	if info, err := dir.Stat(); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return uint64(st.Dev), st.Ino
		}
	}
	return 0, 0
}

func (m *Manager) ownerProject(ctx context.Context, peer string, req projectCheckout) (projectSnapshot, error) {
	req.Options = req.Options.normalized()
	validTarget := (req.HomeRelative != "" && validHomeBorrowPath(req.HomeRelative)) ||
		(req.HomeRelative == "" && validProjectPath(req.Relative))
	if !loanID(req.ID) || !validTarget || !validSecretSelection(req.SecretFiles) {
		return projectSnapshot{}, fmt.Errorf("%w: invalid project or credential selection", ErrBadRequest)
	}
	m.projectLendMu.Lock()
	defer m.projectLendMu.Unlock()
	file := m.projectOwnerFile(req.ID)
	var prior projectLoan
	readJSON(file, &prior)
	if prior.ID != "" {
		if prior.Peer != peer || prior.Relative != req.Relative || prior.HomeRelative != req.HomeRelative || prior.Status == "returned" || !slices.Equal(prior.SecretFiles, req.SecretFiles) {
			return projectSnapshot{}, ErrConflict
		}
		return prior.Base, nil
	}
	dir, err := m.openCheckoutSource(req)
	if err != nil {
		return projectSnapshot{}, err
	}
	defer dir.Close()
	device, inode := folderIdentity(dir)
	if inode == 0 {
		return projectSnapshot{}, errors.New("could not identify project directory")
	}
	// Exclusive lock: refuse lending a folder that is already lent out to another checkout.
	for _, existing := range m.ownerProjectLoans() {
		if existing.Status == "lent" && existing.ID != req.ID && existing.Device == device && existing.Inode == inode {
			return projectSnapshot{}, fmt.Errorf("%w: folder is already lent to %s", ErrConflict, firstNonEmpty(existing.PeerName, m.deviceName(existing.Peer), existing.Peer))
		}
	}
	base, err := projectManifestWithOptions(ctx, projectFD(dir), req.Options)
	if err != nil {
		return projectSnapshot{}, err
	}
	if !validProjectSnapshotWithOptions(base, req.Options) {
		return projectSnapshot{}, errors.New("invalid project snapshot")
	}
	if _, err := m.projectSecrets(req.SecretFiles); err != nil {
		return projectSnapshot{}, err
	}
	if _, err := m.projectExternalRefs(req.Options.IncludeExternalRefs); err != nil {
		return projectSnapshot{}, err
	}
	rel := req.Relative
	if rel == "" {
		rel = path.Base(req.HomeRelative)
	}
	loan := projectLoan{projectCheckout: projectCheckout{
		projectItem: projectItem{
			Relative:     rel,
			HomeRelative: req.HomeRelative,
			Peer:         peer,
			PeerName:     m.deviceName(peer),
			ID:           req.ID,
			Status:       "lent",
			BorrowedAt:   time.Now().UnixMilli(),
		},
		SecretFiles: req.SecretFiles,
		Options:     req.Options,
	}, Base: base, Device: device, Inode: inode}
	return base, storeBorrowRecord(file, loan)
}

func (m *Manager) openLoanProject(loan projectLoan) (*os.File, error) {
	dir, err := m.openCheckoutSource(loan.projectCheckout)
	if err != nil {
		return nil, err
	}
	device, inode := folderIdentity(dir)
	if device != loan.Device || inode != loan.Inode {
		dir.Close()
		return nil, fmt.Errorf("%w: the owner's project directory moved or was replaced", ErrConflict)
	}
	return dir, nil
}

// HTTP calls that can carry a project archive use the LAN-only peer client.
func (m *Manager) projectCall(ctx context.Context, peer, method, endpoint string, body io.Reader) (*http.Response, error) {
	if m.ProjectRequest == nil {
		return nil, errors.New("project borrowing needs a direct LAN connection")
	}
	res, err := m.ProjectRequest(ctx, peer, method, projectAPI+endpoint, body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		var failure struct{ Message string }
		_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&failure)
		return nil, errors.New(firstNonEmpty(failure.Message, res.Status))
	}
	return res, nil
}

func (m *Manager) checkoutProject(ctx context.Context, req projectCheckout) (projectItem, error) {
	req.Options = req.Options.normalized()
	validTarget := (req.HomeRelative != "" && validHomeBorrowPath(req.HomeRelative)) ||
		(req.HomeRelative == "" && validProjectPath(req.Relative))
	if !validTarget || req.Peer == "" || !validSecretSelection(req.SecretFiles) {
		return projectItem{}, fmt.Errorf("%w: choose a paired device and a valid project folder", ErrBadRequest)
	}
	rel := req.Relative
	if rel == "" {
		rel = path.Base(req.HomeRelative)
	}
	m.projectBorrowMu.Lock()
	defer m.projectBorrowMu.Unlock()
	loan := projectLoan{projectCheckout: projectCheckout{
		projectItem: projectItem{
			Relative:     rel,
			HomeRelative: req.HomeRelative,
			Peer:         req.Peer,
			PeerName:     m.deviceName(req.Peer),
			ID:           newID(),
			Status:       "pending",
			BorrowedAt:   time.Now().UnixMilli(),
		},
		SecretFiles: req.SecretFiles,
		Options:     req.Options,
	}}
	for _, prior := range m.localProjectLoans() {
		if prior.Peer == req.Peer && prior.Relative == rel && prior.HomeRelative == req.HomeRelative && prior.Status != "returned" {
			if prior.Status == "borrowed" {
				return prior.projectItem, nil
			}
			loan = prior
			break
		}
	}
	root := m.projectWorkRoot()
	dest := projectLocation(root, loan.ID, loan.Relative)
	loan.Path = dest
	if len(loan.SecretFiles) > 0 || len(loan.Options.IncludeExternalRefs) > 0 {
		loan.Secrets = filepath.Join(root, loan.ID, "secrets")
	}
	file := m.projectLocalFile(loan.ID)
	if err := storeBorrowRecord(file, loan); err != nil {
		return projectItem{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return projectItem{}, err
	}
	raw, _ := json.Marshal(loan.projectCheckout)
	res, err := m.projectCall(ctx, loan.Peer, http.MethodPost, "/loan", bytes.NewReader(raw))
	if err != nil {
		return projectItem{}, err
	}
	var base projectSnapshot
	err = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&base)
	res.Body.Close()
	if err != nil || !validProjectSnapshotWithOptions(base, loan.Options) {
		return projectItem{}, errors.New("the owner returned an invalid project snapshot")
	}
	loan.Base = base
	if err := storeBorrowRecord(file, loan); err != nil {
		return projectItem{}, err
	}
	if _, err := os.Lstat(dest); errors.Is(err, os.ErrNotExist) {
		res, err = m.projectCall(ctx, loan.Peer, http.MethodGet, "/loan/"+loan.ID+"/archive", nil)
		if err != nil {
			return projectItem{}, err
		}
		if _, err := transfer.PullTar(ctx, res.Body, "gzip", loan.Peer, base.Manifest, dest, nil); err != nil {
			return projectItem{}, err
		}
	} else if err != nil {
		return projectItem{}, err
	} else {
		actual, err := projectManifestWithOptions(ctx, dest, loan.Options)
		if err != nil || !slices.Equal(actual.Manifest.Entries, base.Manifest.Entries) {
			return projectItem{}, errors.New("the pending checkout's working files changed before verification")
		}
	}
	if err := setProjectModes(dest, base); err != nil {
		return projectItem{}, err
	}
	if loan.Secrets != "" {
		if err := m.receiveProjectSecrets(ctx, loan); err != nil {
			return projectItem{}, err
		}
	}
	loan.Status = "borrowed"
	return loan.projectItem, storeBorrowRecord(file, loan)
}

func (m *Manager) receiveProjectSecrets(ctx context.Context, loan projectLoan) error {
	res, err := m.projectCall(ctx, loan.Peer, http.MethodGet, "/loan/"+loan.ID+"/secrets", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var secrets map[string][]byte
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&secrets); err != nil {
		return err
	}
	expected := make([]string, 0, len(loan.SecretFiles)+len(loan.Options.IncludeExternalRefs))
	expected = append(expected, loan.SecretFiles...)
	for _, ext := range loan.Options.IncludeExternalRefs {
		expected = append(expected, "external/"+filepath.Base(ext))
	}
	if len(secrets) != len(expected) {
		return errors.New("the owner's credential selection changed")
	}
	var size int
	for _, name := range expected {
		data, ok := secrets[name]
		size += len(data)
		if !ok || size > (3<<20) {
			return errors.New("the owner returned an invalid credential selection")
		}
		if err := storeBorrowFile(filepath.Join(loan.Secrets, filepath.FromSlash(name)), data); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) returnProject(ctx context.Context, id string) (projectItem, error) {
	if !loanID(id) {
		return projectItem{}, ErrBadRequest
	}
	m.projectBorrowMu.Lock()
	defer m.projectBorrowMu.Unlock()
	file := m.projectLocalFile(id)
	var loan projectLoan
	readJSON(file, &loan)
	if loan.Status == "returned" {
		return loan.projectItem, nil
	}
	if loan.ID != id || loan.Status != "borrowed" {
		return projectItem{}, fmt.Errorf("%w: finish the project checkout first", ErrBadRequest)
	}
	for _, s := range m.List() {
		if s.Live && (s.Cwd == loan.Path || strings.HasPrefix(s.Cwd, loan.Path+string(os.PathSeparator))) {
			return projectItem{}, fmt.Errorf("%w: close local chats using this project before returning it", ErrBusy)
		}
	}
	current, err := projectManifestWithOptions(ctx, loan.Path, loan.Options)
	if err != nil {
		return projectItem{}, err
	}
	delta, include := makeProjectChanges(loan.Base, current)
	root, err := os.OpenRoot(loan.Path)
	if err != nil {
		return projectItem{}, err
	}
	for _, name := range delta.Delete {
		if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			root.Close()
			return projectItem{}, fmt.Errorf("checkout file became a symlink or changed type: %s", name)
		}
	}
	root.Close()

	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > 32<<20 {
		return projectItem{}, errors.New("project changes exceed the metadata limit")
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		prefix := binary.BigEndian.AppendUint32(nil, uint32(len(raw)))
		prefix = append(prefix, raw...)
		_, err := writer.Write(prefix)
		if err == nil {
			err = writeProjectTarWithOptions(ctx, loan.Path, include, loan.Options, writer)
		}
		_ = writer.CloseWithError(err)
	}()
	res, err := m.projectCall(ctx, loan.Peer, http.MethodPost, "/loan/"+id+"/return", reader)
	if err != nil {
		return projectItem{}, err
	}
	res.Body.Close()
	if loan.Secrets != "" {
		if err := os.RemoveAll(loan.Secrets); err != nil {
			return projectItem{}, err
		}
	}
	loan.Status, loan.Secrets = "returned", ""
	return loan.projectItem, storeBorrowRecord(file, loan)
}

func parseProjectChanges(input io.Reader, opts ProjectBorrowOptions) (projectChanges, error) {
	var n uint32
	if binary.Read(input, binary.BigEndian, &n) != nil || n == 0 || n > 32<<20 {
		return projectChanges{}, ErrBadRequest
	}
	raw := make([]byte, n)
	var changes projectChanges
	entriesLimit := maxProjectEntries
	if opts.hasHeavyIncludes() {
		entriesLimit = maxOptInProjectEntries
	}
	if _, err := io.ReadFull(input, raw); err != nil || json.Unmarshal(raw, &changes) != nil ||
		!validProjectSnapshotWithOptions(changes.projectSnapshot, opts) || len(changes.Delete) > entriesLimit {
		return projectChanges{}, fmt.Errorf("%w: invalid project changes", ErrBadRequest)
	}
	return changes, nil
}

func (m *Manager) acceptProject(ctx context.Context, loan projectLoan, input io.Reader) error {
	changes, err := parseProjectChanges(input, loan.Options)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(changes)
	sum := xxhash.Sum64(raw)
	if loan.Status == "returned" {
		if loan.ReturnedXXH64 == sum {
			return nil
		}
		return fmt.Errorf("%w: a prior set of changes was already returned. New edits are still on this device", ErrConflict)
	}
	base := projectEntries(loan.Base.Manifest)
	for _, deleted := range changes.Delete {
		if _, found := base[deleted]; !found {
			return fmt.Errorf("%w: return contains an unknown deletion", ErrBadRequest)
		}
	}
	owner, err := m.openLoanProject(loan)
	if err != nil {
		return err
	}
	defer owner.Close()
	stage, err := os.MkdirTemp(filepath.Dir(m.projectOwnerFile(loan.ID)), ".return-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dest := filepath.Join(stage, "verified")
	if _, err := transfer.PullTar(ctx, io.NopCloser(input), "gzip", loan.Peer, changes.Manifest, dest, nil); err != nil {
		return err
	}
	folder := projectFD(owner)
	if err := projectsync.CheckWorkingDeletes(ctx, folder, changes.Delete, base); err != nil {
		return err
	}
	if err := projectsync.ApplyWorking(ctx, folder, dest, changes.Manifest, base); err != nil {
		return err
	}
	if err := setProjectModes(folder, changes.projectSnapshot); err != nil {
		return err
	}
	if err := projectsync.ApplyWorkingDeletes(ctx, folder, changes.Delete, base); err != nil {
		return err
	}
	loan.Status, loan.ReturnedXXH64 = "returned", sum
	return storeBorrowRecord(m.projectOwnerFile(loan.ID), loan)
}

func (m *Manager) projectSecretsEnv(cwd string) string {
	for _, loan := range m.localProjectLoans() {
		if loan.Status == "borrowed" && loan.Secrets != "" &&
			(cwd == loan.Path || strings.HasPrefix(cwd, loan.Path+string(os.PathSeparator))) {
			return loan.Secrets
		}
	}
	return ""
}

func (m *Manager) projectRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Prefix+"/project-inspect", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.InspectProject(r.URL.Query().Get("path"))
		reply(w, info, err)
	})
	mux.HandleFunc("GET "+Prefix+"/project-file", func(w http.ResponseWriter, r *http.Request) {
		reveal := r.URL.Query().Get("reveal") == "1" &&
			(r.Header.Get(PeerHeader) == "" || r.Header.Get(HubAccessHeader) == "manage")
		preview, err := m.ReadProjectFileRevealed(r.URL.Query().Get("path"), r.URL.Query().Get("file"), reveal)
		reply(w, preview, err)
	})
	mux.HandleFunc("GET "+projectAPI, func(w http.ResponseWriter, r *http.Request) {
		projects, workspaces := m.projectCatalog(r.Header.Get(PeerHeader) == "")
		send(w, map[string]any{"projects": projects, "workspaces": workspaces, "loans": m.projectLoansSummary()})
	})
	mux.HandleFunc("POST "+projectAPI+"/checkout", func(w http.ResponseWriter, r *http.Request) {
		var req projectCheckout
		if decode(w, r, &req) {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
			defer cancel()
			item, err := m.checkoutProject(ctx, req)
			reply(w, item, err)
		}
	})
	mux.HandleFunc("POST "+projectAPI+"/return/{id}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
		defer cancel()
		item, err := m.returnProject(ctx, r.PathValue("id"))
		reply(w, item, err)
	})
	mux.HandleFunc("POST "+projectAPI+"/unlock/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		reply(w, map[string]string{"status": "unlocked"}, m.forceUnlockOwnerLoan(r.PathValue("id")))
	})
	mux.HandleFunc("POST "+projectAPI+"/loan", func(w http.ResponseWriter, r *http.Request) {
		peer := r.Header.Get(PeerHeader)
		if peer == "" {
			fail(w, ErrBadRequest)
			return
		}
		var req projectCheckout
		if decode(w, r, &req) {
			base, err := m.ownerProject(r.Context(), peer, req)
			reply(w, base, err)
		}
	})
	mux.HandleFunc(projectAPI+"/loan/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		peer, id := r.Header.Get(PeerHeader), r.PathValue("id")
		if peer == "" || !loanID(id) {
			fail(w, ErrBadRequest)
			return
		}
		m.projectLendMu.Lock()
		defer m.projectLendMu.Unlock()
		var loan projectLoan
		readJSON(m.projectOwnerFile(id), &loan)
		if loan.ID != id || loan.Peer != peer {
			fail(w, ErrConflict)
			return
		}
		action := r.PathValue("action")
		switch {
		case r.Method == http.MethodPost && action == "return":
			reply(w, map[string]string{"status": "returned"}, m.acceptProject(r.Context(), loan, r.Body))
		case loan.Status != "lent":
			fail(w, ErrConflict)
		case r.Method == http.MethodGet && action == "secrets":
			values, err := m.projectSecrets(loan.SecretFiles)
			if err != nil {
				fail(w, err)
				return
			}
			extVals, err := m.projectExternalRefs(loan.Options.IncludeExternalRefs)
			if err != nil {
				fail(w, err)
				return
			}
			for k, v := range extVals {
				values[k] = v
			}
			reply(w, values, nil)
		case r.Method == http.MethodGet && action == "archive":
			folder, err := m.openLoanProject(loan)
			if err != nil {
				fail(w, err)
				return
			}
			defer folder.Close()
			w.Header().Set("Content-Type", "application/gzip")
			w.Header().Set("Cache-Control", "no-store")
			if err := writeProjectTarWithOptions(r.Context(), projectFD(folder), nil, loan.Options, w); err != nil {
				// The receiver verifies the whole manifest before publishing.
				return
			}
		default:
			http.NotFound(w, r)
		}
	})
}
