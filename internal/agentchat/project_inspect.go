// Inspects polyglot project folders for docs, multi-framework dependencies, env/credential files, borrow options, and offline-readiness checks.
package agentchat

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"covey/internal/filesproviders"
	"covey/internal/hubstore"
)

// ProjectDoc describes a key project documentation file (AGENTS.md, INDEX.md, PROGRESS.md, HANDOFF.md, etc.).
type ProjectDoc struct {
	Name        string `json:"name"`
	Relative    string `json:"relative"`
	Size        int64  `json:"size"`
	ModifiedUTC string `json:"modified_utc,omitempty"`
}

// ProjectDep describes one declared dependency in a manifest.
type ProjectDep struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Dev     bool   `json:"dev,omitempty"`
	Source  string `json:"source,omitempty"`
}

// ProjectStack describes one detected language or framework in a project (a folder may have many).
type ProjectStack struct {
	Kind       string            `json:"kind"`     // flutter, android, node, go, rust, python, docker, firebase, appwrite, supabase
	Label      string            `json:"label"`    // Flutter / Dart, Android / Gradle, Node.js (Next.js), Go, Rust, Python…
	Subpath    string            `json:"subpath"`  // "." or relative subdir like "app", "app/android", "relay"
	Manifest   string            `json:"manifest"` // relative manifest file path
	Name       string            `json:"name,omitempty"`
	Toolchain  map[string]string `json:"toolchain,omitempty"` // sdk, go, ndk, compileSdk, gradle, node, python, rust…
	Deps       []ProjectDep      `json:"deps,omitempty"`
	DevDeps    []ProjectDep      `json:"dev_deps,omitempty"`
	PackageDir string            `json:"package_dir,omitempty"` // e.g. node_modules, vendor, .venv
	BuildDirs  []string          `json:"build_dirs,omitempty"`  // detected generated output dirs
}

// ProjectEnvFile describes an env, signing, SDK config, or credential file in or referenced by the project.
type ProjectEnvFile struct {
	Relative    string `json:"relative"`
	Kind        string `json:"kind"` // env, env_template, keystore, signing_config, firebase, sdk_config, secret
	Size        int64  `json:"size"`
	Included    bool   `json:"included"`
	ExternalRef string `json:"external_ref,omitempty"` // absolute path outside project (e.g. key.properties storeFile)
	ExternalOK  bool   `json:"external_ok,omitempty"`
	Warning     string `json:"warning,omitempty"`
	Redactable  bool   `json:"redactable,omitempty"`
}

// ProjectBorrowOption describes a toggleable directory or external asset detected in this folder.
type ProjectBorrowOption struct {
	ID             string `json:"id"`
	Path           string `json:"path"`            // relative path (or external ref ID)
	Label          string `json:"label"`           // human-readable label
	Category       string `json:"category"`        // git, packages, generated, external_credential
	Stack          string `json:"stack,omitempty"` // node, flutter, android, rust, go, python…
	Bytes          int64  `json:"bytes"`
	Files          int    `json:"files"`
	DefaultInclude bool   `json:"default_include"`
	Warning        string `json:"warning,omitempty"`
}

// ProjectReadinessItem flags an offline-build or portability check before borrowing.
type ProjectReadinessItem struct {
	Severity string `json:"severity"` // ok, warn, action
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

// ProjectLoanState summarizes an active or recent borrow/lend lock on a folder.
type ProjectLoanState struct {
	ID         string               `json:"id,omitempty"`
	Status     string               `json:"status"` // none, lent, borrowed, pending, returned
	Relative   string               `json:"relative,omitempty"`
	Path       string               `json:"path,omitempty"`
	Peer       string               `json:"peer,omitempty"`
	PeerName   string               `json:"peer_name,omitempty"`
	SecretsDir string               `json:"secrets_dir,omitempty"`
	BorrowedAt int64                `json:"borrowed_at,omitempty"`
	Options    ProjectBorrowOptions `json:"options,omitempty"`
}

// ProjectInspection is returned by GET /v1/chat/project-inspect.
type ProjectInspection struct {
	Path           string                 `json:"path"`
	Name           string                 `json:"name"`
	HomeRelative   string                 `json:"home_relative,omitempty"`
	ProjectsRel    string                 `json:"projects_relative,omitempty"`
	CanBorrow      bool                   `json:"can_borrow"`
	BorrowReason   string                 `json:"borrow_reason,omitempty"`
	GitBranch      string                 `json:"git_branch,omitempty"`
	HasGit         bool                   `json:"has_git"`
	Docs           []ProjectDoc           `json:"docs"`
	Stacks         []ProjectStack         `json:"stacks"`
	EnvFiles       []ProjectEnvFile       `json:"env_files"`
	BorrowOptions  []ProjectBorrowOption  `json:"borrow_options"`
	Readiness      []ProjectReadinessItem `json:"readiness"`
	HubSecrets     []string               `json:"hub_secrets,omitempty"`
	ProjectSecrets []hubstore.Entry       `json:"project_secrets,omitempty"`
	AllSecrets     []hubstore.Entry       `json:"all_secrets,omitempty"`
	SecretLeases   []hubstore.Lease       `json:"secret_leases,omitempty"`
	StoreStatus    hubstore.Status        `json:"store_status"`
	Loan           ProjectLoanState       `json:"loan"`
}

// ProjectFilePreview is returned by GET /v1/chat/project-file.
type ProjectFilePreview struct {
	Path     string `json:"path"`
	Relative string `json:"relative"`
	Content  string `json:"content"`
	Redacted bool   `json:"redacted,omitempty"`
	Truncate bool   `json:"truncated,omitempty"`
	Size     int64  `json:"size"`
}

// resolveInspectDir verifies folder is an existing directory inside home (or an existing local path)
// and rejects symlink escapes or protected home/system directories.
func (m *Manager) resolveInspectDir(rawPath string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(rawPath))
	if clean == "" || clean == "." {
		return "", fmt.Errorf("%w: folder path required", ErrBadRequest)
	}
	home := filepath.Clean(m.home())
	if !filepath.IsAbs(clean) {
		clean = filepath.Join(home, clean)
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%w: folder not found", ErrBadRequest)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: not a directory", ErrBadRequest)
	}
	resolvedHome, err := filepath.EvalSymlinks(home)
	if err == nil && resolved == resolvedHome {
		return "", fmt.Errorf("%w: cannot inspect home directory directly", ErrBadRequest)
	}
	if resolvedHome != "" && !strings.HasPrefix(resolved, resolvedHome+string(os.PathSeparator)) &&
		!isQuickChatDir(resolved, m.Launcher.environ()) {
		return "", fmt.Errorf("%w: folder must be inside home", ErrBadRequest)
	}
	return resolved, nil
}

// InspectProject analyzes a folder for docs, multi-framework dependencies, env/credentials,
// borrowable packages vs generated outputs, offline readiness, and active borrow/lend locks.
func (m *Manager) InspectProject(rawPath string) (ProjectInspection, error) {
	dir, err := m.resolveInspectDir(rawPath)
	if err != nil {
		return ProjectInspection{}, err
	}
	home := filepath.Clean(m.home())
	resolvedHome, _ := filepath.EvalSymlinks(home)
	if resolvedHome == "" {
		resolvedHome = home
	}

	out := ProjectInspection{
		Path:          dir,
		Name:          filepath.Base(dir),
		Docs:          []ProjectDoc{},
		Stacks:        []ProjectStack{},
		EnvFiles:      []ProjectEnvFile{},
		BorrowOptions: []ProjectBorrowOption{},
		Readiness:     []ProjectReadinessItem{},
		Loan:          ProjectLoanState{Status: "none"},
	}

	if rel, err := filepath.Rel(resolvedHome, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		out.HomeRelative = filepath.ToSlash(rel)
		if after, ok := strings.CutPrefix(out.HomeRelative, "@Projects/"); ok && after != "" && !strings.HasPrefix(after, ".covey-borrowed") {
			out.ProjectsRel = after
		}
		if validHomeBorrowPath(out.HomeRelative) {
			out.CanBorrow = true
		} else {
			out.BorrowReason = "Protected or temporary directory cannot be borrowed"
		}
	} else {
		out.BorrowReason = "Only folders inside your home directory can be borrowed"
	}

	// Attach live loan/lock state.
	if loan := m.folderLoanState(dir); loan.Status != "none" {
		out.Loan = loan
	}

	// 1. Key documentation files.
	docCandidates := []string{
		"AGENTS.md", "CLAUDE.md", "agents/INDEX.md", "INDEX.md",
		"docs/PROJECT_MAP.md", "PROGRESS.md", "HANDOFF.md", "DECISSIONS.md", "README.md",
	}
	for _, rel := range docCandidates {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() {
			out.Docs = append(out.Docs, ProjectDoc{
				Name:        rel,
				Relative:    rel,
				Size:        info.Size(),
				ModifiedUTC: info.ModTime().UTC().Format(time.RFC3339),
			})
		}
	}

	// 2. Git metadata & .git borrow option.
	if gitInfo, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && gitInfo.IsDir() {
		out.HasGit = true
		out.GitBranch = readGitBranch(filepath.Join(dir, ".git"))
		sz, cnt := dirStatsBounded(filepath.Join(dir, ".git"), 50000)
		label := ".git history"
		if out.GitBranch != "" {
			label = fmt.Sprintf(".git history (%s)", out.GitBranch)
		}
		out.BorrowOptions = append(out.BorrowOptions, ProjectBorrowOption{
			ID:             "git:.git",
			Path:           ".git",
			Label:          label,
			Category:       "git",
			Bytes:          sz,
			Files:          cnt,
			DefaultInclude: true,
		})
	}

	// 3. Load recursive .gitignore rules and walk up to depth 3 for polyglot manifests,
	// env/credential files, package dirs, and generated/ignored dirs.
	gi := loadProjectGitignore(dir)
	seenEnv := map[string]bool{}
	seenOpt := map[string]bool{}
	externalRefs := map[string]ProjectEnvFile{}
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		if depth > 3 {
			return
		}
		cur := dir
		if rel != "" {
			cur = filepath.Join(dir, filepath.FromSlash(rel))
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			return
		}
		sub := "."
		if rel != "" {
			sub = rel
		}
		names := map[string]fs.DirEntry{}
		for _, e := range entries {
			names[e.Name()] = e
		}

		// Detect stacks in this directory.
		if _, ok := names["pubspec.yaml"]; ok {
			out.Stacks = append(out.Stacks, parseFlutterStack(dir, sub, cur))
		}
		if _, ok := names["build.gradle.kts"]; ok {
			out.Stacks = append(out.Stacks, parseAndroidGradleStack(dir, sub, cur, "build.gradle.kts"))
		} else if _, ok := names["build.gradle"]; ok {
			out.Stacks = append(out.Stacks, parseAndroidGradleStack(dir, sub, cur, "build.gradle"))
		}
		if _, ok := names["package.json"]; ok {
			out.Stacks = append(out.Stacks, parseNodeStack(dir, sub, cur))
		}
		if _, ok := names["go.mod"]; ok {
			out.Stacks = append(out.Stacks, parseGoStack(dir, sub, cur))
		}
		if _, ok := names["Cargo.toml"]; ok {
			out.Stacks = append(out.Stacks, parseRustStack(dir, sub, cur))
		}
		if _, ok := names["pyproject.toml"]; ok {
			out.Stacks = append(out.Stacks, parsePythonStack(dir, sub, cur, "pyproject.toml"))
		} else if _, ok := names["requirements.txt"]; ok {
			out.Stacks = append(out.Stacks, parsePythonStack(dir, sub, cur, "requirements.txt"))
		}
		if _, ok := names["firebase.json"]; ok {
			out.Stacks = append(out.Stacks, ProjectStack{
				Kind: "firebase", Label: "Firebase", Subpath: sub, Manifest: joinRel(sub, "firebase.json"),
			})
		}
		if _, ok := names["appwrite.json"]; ok {
			out.Stacks = append(out.Stacks, ProjectStack{
				Kind: "appwrite", Label: "Appwrite", Subpath: sub, Manifest: joinRel(sub, "appwrite.json"),
			})
		}

		// Inspect entries for env/credential files and package/generated dirs.
		for _, e := range entries {
			name := e.Name()
			childRel := joinRel(rel, name)
			full := filepath.Join(cur, name)
			if e.Type()&os.ModeSymlink != 0 {
				continue
			}
			if e.IsDir() {
				if name == ".git" || name == ".covey-borrowed" {
					continue
				}
				if opt, ok := classifyProjectDir(name, childRel, full, names); ok {
					if opt.Category == "generated" && gi.Matches(childRel, true) {
						opt.Label = fmt.Sprintf("%s (generated · .gitignore)", childRel)
					}
					if !seenOpt[childRel] {
						seenOpt[childRel] = true
						out.BorrowOptions = append(out.BorrowOptions, opt)
					}
					continue // do not recurse into package/generated dirs
				}
				if gi.Matches(childRel, true) {
					if !seenOpt[childRel] {
						seenOpt[childRel] = true
						sz, cnt := dirStatsBounded(full, 15000)
						out.BorrowOptions = append(out.BorrowOptions, ProjectBorrowOption{
							ID:             "gen:" + childRel,
							Path:           childRel,
							Label:          fmt.Sprintf("%s (.gitignore)", childRel),
							Category:       "generated",
							Bytes:          sz,
							Files:          cnt,
							DefaultInclude: false,
							Warning:        "Ignored by .gitignore — excluded by default to keep transfers clean",
						})
					}
					continue
				}
				if strings.HasPrefix(name, ".") {
					continue
				}
				walk(childRel, depth+1)
				continue
			}
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if envFile, ok := classifyEnvOrCredentialFile(name, childRel, full, dir, info.Size()); ok {
				if !seenEnv[childRel] {
					seenEnv[childRel] = true
					out.EnvFiles = append(out.EnvFiles, envFile)
					if envFile.ExternalRef != "" {
						externalRefs[envFile.ExternalRef] = envFile
					}
				}
			}
		}
	}
	walk("", 0)

	// Add external keystore / credential bundle options (e.g. key.properties storeFile outside repo).
	for extPath, ef := range externalRefs {
		if !ef.ExternalOK {
			continue
		}
		if st, err := os.Stat(extPath); err == nil && st.Mode().IsRegular() {
			out.BorrowOptions = append(out.BorrowOptions, ProjectBorrowOption{
				ID:             "ext:" + extPath,
				Path:           extPath,
				Label:          fmt.Sprintf("Release keystore (%s)", filepath.Base(extPath)),
				Category:       "external_credential",
				Stack:          "android",
				Bytes:          st.Size(),
				Files:          1,
				DefaultInclude: true,
				Warning:        fmt.Sprintf("Referenced by %s outside this folder", ef.Relative),
			})
		}
	}

	// List available Agent Hub credential metadata (names & fields only, never values)
	// and highlight entries matching this project folder so users can inspect them directly.
	st := m.Secrets()
	out.StoreStatus = st.Status()
	out.SecretLeases = st.Leases()
	if metas, err := st.List(); err == nil {
		out.AllSecrets = metas
		tokens := projectMatchTokens(dir, out.HomeRelative)
		for _, meta := range metas {
			out.HubSecrets = append(out.HubSecrets, meta.Name)
			if secretMatchesProject(meta, dir, tokens) {
				out.ProjectSecrets = append(out.ProjectSecrets, meta)
			}
		}
		sort.Strings(out.HubSecrets)
	}

	// Build offline-readiness checklist so users know every gotcha before turning off the lender.
	out.Readiness = buildOfflineReadiness(out.Stacks, out.EnvFiles, out.BorrowOptions)
	return out, nil
}

// ReadProjectFile reads a file inside a project folder safely for viewing in the UI.
// Env/signing/credential files are redacted to keys-only (values replaced with "•••")
// unless the file is an example template, so secrets are never leaked into previews/logs.
func (m *Manager) ReadProjectFile(rawPath, rel string) (ProjectFilePreview, error) {
	return m.readProjectFile(rawPath, rel, false)
}

// ReadProjectFileRevealed reads a project file, optionally revealing .env/config values for
// the device owner (binary keystores are never revealed).
func (m *Manager) ReadProjectFileRevealed(rawPath, rel string, reveal bool) (ProjectFilePreview, error) {
	return m.readProjectFile(rawPath, rel, reveal)
}

func (m *Manager) readProjectFile(rawPath, rel string, reveal bool) (ProjectFilePreview, error) {
	dir, err := m.resolveInspectDir(rawPath)
	if err != nil {
		return ProjectFilePreview{}, err
	}
	rel = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/"))
	if rel == "" || rel == "." || filesproviders.ValidPath(rel) != nil {
		return ProjectFilePreview{}, fmt.Errorf("%w: invalid file path", ErrBadRequest)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ProjectFilePreview{}, err
	}
	defer root.Close()
	info, err := root.Lstat(rel)
	if err != nil {
		return ProjectFilePreview{}, fmt.Errorf("%w: file not found", ErrBadRequest)
	}
	if !info.Mode().IsRegular() {
		return ProjectFilePreview{}, fmt.Errorf("%w: not a regular file", ErrBadRequest)
	}
	f, err := root.Open(rel)
	if err != nil {
		return ProjectFilePreview{}, err
	}
	defer f.Close()
	const maxPreview = 256 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxPreview+1))
	if err != nil {
		return ProjectFilePreview{}, err
	}
	truncated := len(data) > maxPreview
	if truncated {
		data = data[:maxPreview]
	}
	base := path.Base(rel)
	ext := strings.ToLower(path.Ext(base))
	if ext == ".jks" || ext == ".keystore" || ext == ".p12" || ext == ".pfx" {
		return ProjectFilePreview{
			Path:     filepath.Join(dir, filepath.FromSlash(rel)),
			Relative: rel,
			Content:  fmt.Sprintf("Binary keystore file (%d bytes). Values are never displayed.", info.Size()),
			Redacted: true,
			Size:     info.Size(),
		}, nil
	}
	content := string(data)
	redacted := false
	if shouldRedactPreview(base) && !reveal {
		content = redactKeyValues(content)
		redacted = true
	}
	return ProjectFilePreview{
		Path:     filepath.Join(dir, filepath.FromSlash(rel)),
		Relative: rel,
		Content:  content,
		Redacted: redacted,
		Truncate: truncated,
		Size:     info.Size(),
	}, nil
}

// projectMatchTokens extracts normalized lowercase identifiers for matching Agent Hub
// credentials to a project folder (folder basename and hyphen/underscore variants).
func projectMatchTokens(dir, homeRel string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		s := strings.ToLower(strings.TrimSpace(raw))
		s = strings.TrimPrefix(s, "@")
		if len(s) < 2 || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	base := filepath.Base(dir)
	add(base)
	add(strings.ReplaceAll(base, "-", "_"))
	add(strings.ReplaceAll(base, "_", "-"))
	// Also match compact alphanumeric form for multi-word names like "dark-gem" -> "darkgem".
	compact := strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(base))
	if len(compact) >= 4 {
		add(compact)
	}
	// If the folder sits directly inside an @-workspace (e.g. @Projects/@Teresol/panel),
	// keep the basename primary; do not pull in unrelated projects sharing a generic folder like "mine".
	_ = homeRel
	return out
}

func secretMatchesProject(e hubstore.Entry, dir string, tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	lowDir := strings.ToLower(filepath.ToSlash(dir))
	if e.Source != "" && strings.Contains(strings.ToLower(filepath.ToSlash(e.Source)), lowDir) {
		return true
	}
	lowName := strings.ToLower(e.Name)
	segments := strings.FieldsFunc(lowName, func(r rune) bool {
		return r == '/' || r == ':' || r == '.' || r == '@'
	})
	for _, tok := range tokens {
		if lowName == tok || strings.HasPrefix(lowName, tok+"/") || strings.HasPrefix(lowName, tok+"-") || strings.HasPrefix(lowName, tok+"_") {
			return true
		}
		for _, seg := range segments {
			if seg == tok {
				return true
			}
		}
		for _, tag := range e.Tags {
			if strings.EqualFold(strings.TrimSpace(tag), tok) {
				return true
			}
		}
		if e.Note != "" && containsWordToken(strings.ToLower(e.Note), tok) {
			return true
		}
	}
	return false
}

func containsWordToken(text, tok string) bool {
	if tok == "" {
		return false
	}
	for i := 0; i < len(text); {
		idx := strings.Index(text[i:], tok)
		if idx < 0 {
			return false
		}
		start := i + idx
		end := start + len(tok)
		leftOK := start == 0 || !isTokenWordByte(text[start-1])
		rightOK := end == len(text) || !isTokenWordByte(text[end])
		if leftOK && rightOK {
			return true
		}
		i = start + 1
	}
	return false
}

func isTokenWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func joinRel(base, name string) string {
	if base == "" || base == "." {
		return name
	}
	return base + "/" + name
}

func readGitBranch(gitDir string) string {
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
		return ref
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return ""
}

func dirStatsBounded(root string, maxFiles int) (int64, int) {
	var total int64
	var count int
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		count++
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		if count >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	return total, count
}

func classifyProjectDir(name, childRel, full string, siblings map[string]fs.DirEntry) (ProjectBorrowOption, bool) {
	// Transferable package / dependency caches (user may want to borrow for offline builds).
	switch name {
	case "node_modules":
		sz, cnt := dirStatsBounded(full, 40000)
		warn := ""
		if hasNativeNodeAddons(full) {
			warn = "Contains compiled native (.node) addons — may need rebuild across CPU architectures (x86_64 ↔ arm64)"
		}
		return ProjectBorrowOption{
			ID: "pkg:" + childRel, Path: childRel, Label: childRel + " (Node packages)",
			Category: "packages", Stack: "node", Bytes: sz, Files: cnt, DefaultInclude: false, Warning: warn,
		}, true
	case "vendor":
		sz, cnt := dirStatsBounded(full, 30000)
		stack := "go"
		if _, ok := siblings["Cargo.toml"]; ok {
			stack = "rust"
		}
		return ProjectBorrowOption{
			ID: "pkg:" + childRel, Path: childRel, Label: childRel + " (vendored packages)",
			Category: "packages", Stack: stack, Bytes: sz, Files: cnt, DefaultInclude: true,
		}, true
	case ".venv", "venv":
		sz, cnt := dirStatsBounded(full, 30000)
		return ProjectBorrowOption{
			ID: "pkg:" + childRel, Path: childRel, Label: childRel + " (Python virtualenv)",
			Category: "packages", Stack: "python", Bytes: sz, Files: cnt, DefaultInclude: false,
			Warning: "Virtualenvs contain host-specific binaries/paths; prefer pip/uv cache on target",
		}, true
	case "Pods":
		sz, cnt := dirStatsBounded(full, 20000)
		return ProjectBorrowOption{
			ID: "pkg:" + childRel, Path: childRel, Label: childRel + " (CocoaPods)",
			Category: "packages", Stack: "flutter", Bytes: sz, Files: cnt, DefaultInclude: false,
		}, true
	}

	// Generated / build output directories (detected & excluded by default, opt-in if desired).
	genStack := map[string]string{
		"build":                "build",
		"dist":                 "node",
		"out":                  "node",
		"target":               "rust",
		".dart_tool":           "flutter",
		".gradle":              "android",
		".kotlin":              "android",
		".cxx":                 "android",
		".externalNativeBuild": "android",
		".next":                "node",
		".nuxt":                "node",
		".svelte-kit":          "node",
		".turbo":               "node",
		".vite":                "node",
		".parcel-cache":        "node",
		"coverage":             "build",
		"__pycache__":          "python",
		".pytest_cache":        "python",
		".mypy_cache":          "python",
		".ruff_cache":          "python",
		"artifacts":            "build",
		".work":                "build",
		".cache":               "build",
		".idea":                "ide",
	}
	if stack, ok := genStack[name]; ok {
		if name == "build" {
			if _, ok := siblings["pubspec.yaml"]; ok {
				stack = "flutter"
			} else if _, ok := siblings["build.gradle.kts"]; ok {
				stack = "android"
			} else if _, ok := siblings["build.gradle"]; ok {
				stack = "android"
			}
		}
		sz, cnt := dirStatsBounded(full, 15000)
		return ProjectBorrowOption{
			ID: "gen:" + childRel, Path: childRel,
			Label:    fmt.Sprintf("%s (generated)", childRel),
			Category: "generated", Stack: stack, Bytes: sz, Files: cnt,
			DefaultInclude: false,
			Warning:        "Generated build/cache output — excluded by default to keep transfers fast and portable",
		}, true
	}
	return ProjectBorrowOption{}, false
}

func hasNativeNodeAddons(nodeModules string) bool {
	found := false
	checked := 0
	_ = filepath.WalkDir(nodeModules, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		checked++
		if strings.HasSuffix(strings.ToLower(d.Name()), ".node") {
			found = true
			return fs.SkipAll
		}
		if checked >= 8000 {
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func classifyEnvOrCredentialFile(name, childRel, full, projectDir string, size int64) (ProjectEnvFile, bool) {
	lower := strings.ToLower(name)
	switch {
	case lower == ".env" || strings.HasPrefix(lower, ".env."):
		if strings.Contains(lower, "example") || strings.Contains(lower, "sample") || strings.Contains(lower, "template") {
			return ProjectEnvFile{Relative: childRel, Kind: "env_template", Size: size, Included: true}, true
		}
		return ProjectEnvFile{Relative: childRel, Kind: "env", Size: size, Included: true, Redactable: true}, true
	case lower == "key.properties":
		ef := ProjectEnvFile{Relative: childRel, Kind: "signing_config", Size: size, Included: true, Redactable: true}
		if props := parsePropertiesFile(full); props["storeFile"] != "" {
			sf := props["storeFile"]
			resolved := sf
			if !filepath.IsAbs(sf) {
				resolved = filepath.Clean(filepath.Join(filepath.Dir(full), sf))
			}
			// Check if keystore lies outside the project folder.
			if rel, err := filepath.Rel(projectDir, resolved); err != nil || strings.HasPrefix(rel, "..") {
				ef.ExternalRef = resolved
				if st, err := os.Stat(resolved); err == nil && st.Mode().IsRegular() {
					ef.ExternalOK = true
					ef.Warning = fmt.Sprintf("storeFile points outside project (%s) — enable external keystore bundle", filepath.Base(resolved))
				} else {
					ef.Warning = fmt.Sprintf("storeFile missing on this device (%s)", sf)
				}
			}
		}
		return ef, true
	case lower == "local.properties":
		ef := ProjectEnvFile{Relative: childRel, Kind: "sdk_config", Size: size, Included: true}
		if props := parsePropertiesFile(full); props["sdk.dir"] != "" || props["flutter.sdk"] != "" || props["ndk.dir"] != "" {
			ef.Warning = "Contains host-specific SDK/NDK paths; target device needs its own local.properties"
		}
		return ef, true
	case lower == "google-services.json" || lower == "googleservice-info.plist":
		return ProjectEnvFile{Relative: childRel, Kind: "firebase", Size: size, Included: true, Redactable: true}, true
	case strings.HasSuffix(lower, ".jks") || strings.HasSuffix(lower, ".keystore") || strings.HasSuffix(lower, ".p12") || strings.HasSuffix(lower, ".pfx"):
		return ProjectEnvFile{Relative: childRel, Kind: "keystore", Size: size, Included: true}, true
	case strings.HasSuffix(lower, ".pem") || strings.Contains(lower, "service-account") || strings.Contains(lower, "credentials.json") ||
		lower == ".npmrc" || lower == ".pypirc":
		return ProjectEnvFile{Relative: childRel, Kind: "secret", Size: size, Included: true, Redactable: true}, true
	}
	return ProjectEnvFile{}, false
}

func shouldRedactPreview(base string) bool {
	lower := strings.ToLower(base)
	if strings.Contains(lower, "example") || strings.Contains(lower, "sample") || strings.Contains(lower, "template") {
		return false
	}
	return lower == ".env" || strings.HasPrefix(lower, ".env.") ||
		lower == "key.properties" || lower == ".npmrc" || lower == ".pypirc" ||
		strings.Contains(lower, "service-account") || strings.Contains(lower, "credentials") ||
		strings.HasSuffix(lower, ".pem")
}

func redactKeyValues(content string) string {
	var out strings.Builder
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := sc.Text()
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "//") {
			out.WriteString(line + "\n")
			continue
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			out.WriteString(line[:eq+1] + "•••\n")
			continue
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 && strings.Contains(line[:colon], `"`) {
			out.WriteString(line[:colon+1] + ` "•••"` + "\n")
			continue
		}
		out.WriteString("•••\n")
	}
	return out.String()
}

func parsePropertiesFile(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func parseFlutterStack(_, sub, cur string) ProjectStack {
	st := ProjectStack{
		Kind: "flutter", Label: "Flutter / Dart", Subpath: sub,
		Manifest: joinRel(sub, "pubspec.yaml"), Toolchain: map[string]string{},
	}
	b, err := os.ReadFile(filepath.Join(cur, "pubspec.yaml"))
	if err != nil {
		return st
	}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		raw := sc.Text()
		trim := strings.TrimSpace(raw)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent == 0 {
			if k, v, ok := strings.Cut(trim, ":"); ok {
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				section = k
				if k == "name" {
					st.Name = strings.Trim(v, `"'`)
				}
			}
			continue
		}
		if indent == 2 {
			if k, v, ok := strings.Cut(trim, ":"); ok {
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				switch section {
				case "environment":
					if k == "sdk" || k == "flutter" {
						st.Toolchain[k] = strings.Trim(v, `"'`)
					}
				case "dependencies":
					st.Deps = append(st.Deps, ProjectDep{Name: k, Version: strings.Trim(v, `"'`)})
				case "dev_dependencies":
					st.DevDeps = append(st.DevDeps, ProjectDep{Name: k, Version: strings.Trim(v, `"'`), Dev: true})
				}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(cur, "build")); err == nil {
		st.BuildDirs = append(st.BuildDirs, joinRel(sub, "build"))
	}
	return st
}

var (
	reCompileSdk = regexp.MustCompile(`compileSdk(?:Version)?\s*=?\s*(\d+)`)
	reMinSdk     = regexp.MustCompile(`minSdk(?:Version)?\s*=?\s*(\d+)`)
	reTargetSdk  = regexp.MustCompile(`targetSdk(?:Version)?\s*=?\s*(\d+)`)
	reNdkVersion = regexp.MustCompile(`ndkVersion\s*=?\s*["']([^"']+)["']`)
	reGradleDist = regexp.MustCompile(`gradle-([0-9][0-9A-Za-z._-]*)-(?:all|bin)\.zip`)
	reGradleDep  = regexp.MustCompile(`(?:implementation|api|ksp|kapt|compileOnly|testImplementation|androidTestImplementation)\s*\(\s*["']([^"']+)["']`)
)

func parseAndroidGradleStack(_, sub, cur, manifest string) ProjectStack {
	st := ProjectStack{
		Kind: "android", Label: "Android / Gradle", Subpath: sub,
		Manifest: joinRel(sub, manifest), Toolchain: map[string]string{},
	}
	// Check both current build.gradle(.kts) and app/build.gradle(.kts) if present.
	filesToRead := []string{filepath.Join(cur, manifest)}
	for _, nested := range []string{"app/build.gradle.kts", "app/build.gradle"} {
		p := filepath.Join(cur, nested)
		if _, err := os.Stat(p); err == nil {
			filesToRead = append(filesToRead, p)
		}
	}
	seenDep := map[string]bool{}
	for _, p := range filesToRead {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := string(b)
		if m := reCompileSdk.FindStringSubmatch(text); len(m) == 2 && st.Toolchain["compileSdk"] == "" {
			st.Toolchain["compileSdk"] = m[1]
		}
		if m := reMinSdk.FindStringSubmatch(text); len(m) == 2 && st.Toolchain["minSdk"] == "" {
			st.Toolchain["minSdk"] = m[1]
		}
		if m := reTargetSdk.FindStringSubmatch(text); len(m) == 2 && st.Toolchain["targetSdk"] == "" {
			st.Toolchain["targetSdk"] = m[1]
		}
		if m := reNdkVersion.FindStringSubmatch(text); len(m) == 2 && st.Toolchain["ndk"] == "" {
			st.Toolchain["ndk"] = m[1]
		}
		for _, m := range reGradleDep.FindAllStringSubmatch(text, 80) {
			coord := m[1]
			if seenDep[coord] {
				continue
			}
			seenDep[coord] = true
			parts := strings.Split(coord, ":")
			name := coord
			ver := ""
			if len(parts) >= 3 {
				name = parts[0] + ":" + parts[1]
				ver = parts[2]
			}
			st.Deps = append(st.Deps, ProjectDep{Name: name, Version: ver})
		}
	}
	if wp, err := os.ReadFile(filepath.Join(cur, "gradle", "wrapper", "gradle-wrapper.properties")); err == nil {
		if m := reGradleDist.FindStringSubmatch(string(wp)); len(m) == 2 {
			st.Toolchain["gradle"] = m[1]
		}
	}
	if _, err := os.Stat(filepath.Join(cur, ".gradle")); err == nil {
		st.BuildDirs = append(st.BuildDirs, joinRel(sub, ".gradle"))
	}
	return st
}

func parseNodeStack(_, sub, cur string) ProjectStack {
	st := ProjectStack{
		Kind: "node", Label: "Node.js", Subpath: sub,
		Manifest: joinRel(sub, "package.json"), Toolchain: map[string]string{},
	}
	b, err := os.ReadFile(filepath.Join(cur, "package.json"))
	if err != nil {
		return st
	}
	var pkg struct {
		Name            string            `json:"name"`
		Engines         map[string]string `json:"engines"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return st
	}
	st.Name = pkg.Name
	for k, v := range pkg.Engines {
		st.Toolchain[k] = v
	}
	switch {
	case pkg.Dependencies["next"] != "" || pkg.DevDependencies["next"] != "":
		st.Label = "Node.js (Next.js)"
	case pkg.Dependencies["nuxt"] != "" || pkg.DevDependencies["nuxt"] != "":
		st.Label = "Node.js (Nuxt)"
	case pkg.DevDependencies["vite"] != "" || pkg.Dependencies["vite"] != "":
		st.Label = "Node.js (Vite)"
	case pkg.Dependencies["react"] != "":
		st.Label = "Node.js (React)"
	case pkg.Dependencies["vue"] != "":
		st.Label = "Node.js (Vue)"
	}
	if _, err := os.Stat(filepath.Join(cur, "pnpm-lock.yaml")); err == nil {
		st.Toolchain["pm"] = "pnpm"
	} else if _, err := os.Stat(filepath.Join(cur, "yarn.lock")); err == nil {
		st.Toolchain["pm"] = "yarn"
	} else if _, err := os.Stat(filepath.Join(cur, "bun.lockb")); err == nil {
		st.Toolchain["pm"] = "bun"
	} else if _, err := os.Stat(filepath.Join(cur, "package-lock.json")); err == nil {
		st.Toolchain["pm"] = "npm"
	}
	for _, k := range sortedKeys(pkg.Dependencies) {
		st.Deps = append(st.Deps, ProjectDep{Name: k, Version: pkg.Dependencies[k]})
	}
	for _, k := range sortedKeys(pkg.DevDependencies) {
		st.DevDeps = append(st.DevDeps, ProjectDep{Name: k, Version: pkg.DevDependencies[k], Dev: true})
	}
	if _, err := os.Stat(filepath.Join(cur, "node_modules")); err == nil {
		st.PackageDir = joinRel(sub, "node_modules")
	}
	return st
}

func parseGoStack(_, sub, cur string) ProjectStack {
	st := ProjectStack{
		Kind: "go", Label: "Go", Subpath: sub,
		Manifest: joinRel(sub, "go.mod"), Toolchain: map[string]string{},
	}
	b, err := os.ReadFile(filepath.Join(cur, "go.mod"))
	if err != nil {
		return st
	}
	inRequire := false
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "module "); ok {
			st.Name = strings.TrimSpace(rest)
			continue
		}
		if rest, ok := strings.CutPrefix(line, "go "); ok {
			st.Toolchain["go"] = strings.TrimSpace(rest)
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			inRequire = false
			continue
		}
		if strings.HasPrefix(line, "require ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "require "))
		} else if !inRequire {
			continue
		}
		indirect := strings.Contains(line, "// indirect")
		if cut, _, ok := strings.Cut(line, "//"); ok {
			line = strings.TrimSpace(cut)
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			dep := ProjectDep{Name: fields[0], Version: fields[1], Dev: indirect}
			if indirect {
				st.DevDeps = append(st.DevDeps, dep)
			} else {
				st.Deps = append(st.Deps, dep)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(cur, "vendor")); err == nil {
		st.PackageDir = joinRel(sub, "vendor")
	}
	return st
}

func parseRustStack(_, sub, cur string) ProjectStack {
	st := ProjectStack{
		Kind: "rust", Label: "Rust", Subpath: sub,
		Manifest: joinRel(sub, "Cargo.toml"), Toolchain: map[string]string{},
	}
	b, err := os.ReadFile(filepath.Join(cur, "Cargo.toml"))
	if err != nil {
		return st
	}
	section := ""
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch section {
		case "package":
			if k == "name" {
				st.Name = strings.Trim(v, `"'`)
			} else if k == "edition" {
				st.Toolchain["edition"] = strings.Trim(v, `"'`)
			}
		case "dependencies":
			st.Deps = append(st.Deps, ProjectDep{Name: k, Version: compactTomlDepVal(v)})
		case "dev-dependencies":
			st.DevDeps = append(st.DevDeps, ProjectDep{Name: k, Version: compactTomlDepVal(v), Dev: true})
		}
	}
	if _, err := os.Stat(filepath.Join(cur, "target")); err == nil {
		st.BuildDirs = append(st.BuildDirs, joinRel(sub, "target"))
	}
	if _, err := os.Stat(filepath.Join(cur, "vendor")); err == nil {
		st.PackageDir = joinRel(sub, "vendor")
	}
	return st
}

func compactTomlDepVal(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `'`) {
		return strings.Trim(v, `"'`)
	}
	if idx := strings.Index(v, "version"); idx >= 0 {
		if _, rest, ok := strings.Cut(v[idx:], "="); ok {
			rest = strings.TrimSpace(rest)
			if end := strings.IndexAny(rest, ",}"); end >= 0 {
				rest = rest[:end]
			}
			return strings.Trim(strings.TrimSpace(rest), `"'`)
		}
	}
	if len(v) > 32 {
		return v[:32] + "…"
	}
	return v
}

func parsePythonStack(_, sub, cur, manifest string) ProjectStack {
	st := ProjectStack{
		Kind: "python", Label: "Python", Subpath: sub,
		Manifest: joinRel(sub, manifest), Toolchain: map[string]string{},
	}
	b, err := os.ReadFile(filepath.Join(cur, manifest))
	if err != nil {
		return st
	}
	if manifest == "requirements.txt" {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
				continue
			}
			st.Deps = append(st.Deps, splitPythonReq(line))
		}
	} else {
		inDeps := false
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "name =") && st.Name == "" {
				_, v, _ := strings.Cut(line, "=")
				st.Name = strings.Trim(strings.TrimSpace(v), `"'`)
			} else if strings.HasPrefix(line, "requires-python") {
				_, v, _ := strings.Cut(line, "=")
				st.Toolchain["python"] = strings.Trim(strings.TrimSpace(v), `"'`)
			} else if strings.HasPrefix(line, "dependencies = [") {
				inDeps = true
				if strings.HasSuffix(line, "]") {
					inDeps = false
				}
				continue
			} else if inDeps {
				if strings.HasPrefix(line, "]") {
					inDeps = false
					continue
				}
				dep := strings.Trim(strings.TrimSuffix(line, ","), `"' `)
				if dep != "" {
					st.Deps = append(st.Deps, splitPythonReq(dep))
				}
			}
		}
	}
	for _, vd := range []string{".venv", "venv"} {
		if _, err := os.Stat(filepath.Join(cur, vd)); err == nil {
			st.PackageDir = joinRel(sub, vd)
			break
		}
	}
	return st
}

func splitPythonReq(s string) ProjectDep {
	for _, sep := range []string{"==", ">=", "<=", "~=", "!=", ">", "<"} {
		if k, v, ok := strings.Cut(s, sep); ok {
			return ProjectDep{Name: strings.TrimSpace(k), Version: sep + strings.TrimSpace(v)}
		}
	}
	return ProjectDep{Name: strings.TrimSpace(s)}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func buildOfflineReadiness(stacks []ProjectStack, envFiles []ProjectEnvFile, opts []ProjectBorrowOption) []ProjectReadinessItem {
	var items []ProjectReadinessItem
	envCount := 0
	for _, ef := range envFiles {
		switch ef.Kind {
		case "env":
			envCount++
		case "sdk_config":
			if ef.Warning != "" {
				items = append(items, ProjectReadinessItem{
					Severity: "warn",
					Title:    ef.Relative + " has host paths",
					Detail:   ef.Warning,
				})
			}
		case "signing_config":
			if ef.ExternalRef != "" {
				sev := "action"
				if ef.ExternalOK {
					sev = "warn"
				}
				items = append(items, ProjectReadinessItem{
					Severity: sev,
					Title:    "External release keystore (" + ef.Relative + ")",
					Detail:   ef.Warning,
				})
			}
		}
	}
	if envCount > 0 {
		items = append(items, ProjectReadinessItem{
			Severity: "ok",
			Title:    fmt.Sprintf("%d .env file(s) detected", envCount),
			Detail:   "Included automatically in the borrow archive so environment variables are ready offline.",
		})
	}
	for _, st := range stacks {
		switch st.Kind {
		case "android":
			var pins []string
			if v := st.Toolchain["compileSdk"]; v != "" {
				pins = append(pins, "compileSdk "+v)
			}
			if v := st.Toolchain["ndk"]; v != "" {
				pins = append(pins, "NDK "+v)
			}
			if v := st.Toolchain["gradle"]; v != "" {
				pins = append(pins, "Gradle "+v)
			}
			if len(pins) > 0 {
				items = append(items, ProjectReadinessItem{
					Severity: "warn",
					Title:    "Android toolchain pins (" + st.Subpath + ")",
					Detail:   strings.Join(pins, " · ") + " — make sure these SDK/NDK/Gradle versions are cached on the target device before going offline.",
				})
			}
		case "flutter":
			if v := st.Toolchain["sdk"]; v != "" {
				items = append(items, ProjectReadinessItem{
					Severity: "warn",
					Title:    "Flutter / Dart SDK (" + st.Subpath + ")",
					Detail:   "Requires Dart " + v + ". Run `flutter pub get` (or cache pub packages) before going offline.",
				})
			}
		case "go":
			if v := st.Toolchain["go"]; v != "" && st.PackageDir == "" {
				items = append(items, ProjectReadinessItem{
					Severity: "warn",
					Title:    "Go " + v + " modules (" + st.Subpath + ")",
					Detail:   "No vendor/ folder detected — run `go mod vendor` or pre-populate GOMODCACHE for offline builds.",
				})
			}
		case "rust":
			if st.PackageDir == "" {
				items = append(items, ProjectReadinessItem{
					Severity: "warn",
					Title:    "Rust crates (" + st.Subpath + ")",
					Detail:   "No vendor/ folder detected — pre-cache crates (`cargo fetch` / `cargo vendor`) for offline builds.",
				})
			}
		}
	}
	for _, opt := range opts {
		if opt.Category == "packages" && opt.Warning != "" {
			items = append(items, ProjectReadinessItem{
				Severity: "warn",
				Title:    opt.Label,
				Detail:   opt.Warning,
			})
		}
	}
	if len(items) == 0 {
		items = append(items, ProjectReadinessItem{
			Severity: "ok",
			Title:    "Self-contained project",
			Detail:   "No external keystores or missing host configs detected.",
		})
	}
	return items
}

// validHomeBorrowPath ensures a home-relative path is a real project folder, never home itself,
// temp quick chats, or protected dot-directories (.ssh, .gnupg, .config, .local, .covey-borrowed).
func validHomeBorrowPath(rel string) bool {
	rel = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "/"))
	if rel == "" || rel == "." || filesproviders.ValidPath(rel) != nil {
		return false
	}
	parts := strings.Split(rel, "/")
	if len(parts) == 0 {
		return false
	}
	first := parts[0]
	if slices.Contains([]string{".ssh", ".gnupg", ".config", ".local", ".cache", ".afzl-covey", ".gemini", ".claude", ".codex", ".qwen", ".npm", ".gradle", ".android", ".pub-cache"}, first) {
		return false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".covey-") || part == ".git" {
			return false
		}
	}
	return true
}
