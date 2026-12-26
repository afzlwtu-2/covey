// Auto-syncs Agent Hub docs (AGENTS.md, memories, guides), the MCP server registry and the zero-knowledge encrypted credential store between devices and the Covey Server Agent, verified by XXH64 and controlled per category in Global Settings.
package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"covey/internal/fileutil"
	"covey/internal/httputil"
	"covey/internal/hubstore"

	"github.com/cespare/xxhash/v2"
)

// Timings for automatic Covey Server sync.
var (
	serverSyncEvery     = 2 * time.Minute
	serverSyncRetryWait = 5 * time.Minute
)

// ServerSyncConfig controls which categories this device auto-syncs with its Covey Server.
// Nil booleans default to true once a Covey Server (Hub) is configured.
type ServerSyncConfig struct {
	AgentHub      *bool `json:"agent_hub,omitempty"`
	MCP           *bool `json:"mcp,omitempty"`
	Secrets       *bool `json:"secrets,omitempty"`
	UnmeteredWiFi *bool `json:"unmetered_wifi,omitempty"`
}

// ResolvedServerSyncConfig carries concrete booleans for UI/API responses.
type ResolvedServerSyncConfig struct {
	AgentHub      bool `json:"agent_hub"`
	MCP           bool `json:"mcp"`
	Secrets       bool `json:"secrets"`
	UnmeteredWiFi bool `json:"unmetered_wifi"`
}

func (c ServerSyncConfig) AgentHubOn() bool      { return boolOr(c.AgentHub, true) }
func (c ServerSyncConfig) MCPOn() bool           { return boolOr(c.MCP, true) }
func (c ServerSyncConfig) SecretsOn() bool       { return boolOr(c.Secrets, true) }
func (c ServerSyncConfig) UnmeteredWiFiOn() bool { return boolOr(c.UnmeteredWiFi, true) }

func (c ServerSyncConfig) Resolved() ResolvedServerSyncConfig {
	return ResolvedServerSyncConfig{
		AgentHub:      c.AgentHubOn(),
		MCP:           c.MCPOn(),
		Secrets:       c.SecretsOn(),
		UnmeteredWiFi: c.UnmeteredWiFiOn(),
	}
}

// ServerSyncCounts summarizes how many items are synced on this device/server.
type ServerSyncCounts struct {
	AgentHubFiles int `json:"agent_hub_files"`
	MCPFiles      int `json:"mcp_files"`
	SecretBlobs   int `json:"secret_blobs"`
	UnmeteredWiFi int `json:"unmetered_wifi"`
}

// ServerSyncStatus is returned by GET/PUT /v1/chat/server-sync and POST /v1/chat/server-sync/now.
type ServerSyncStatus struct {
	Config               ResolvedServerSyncConfig `json:"config"`
	Server               *SeatHubDevice           `json:"server,omitempty"`
	ServerOnline         bool                     `json:"server_online"`
	IsSelf               bool                     `json:"is_self,omitempty"`
	Syncing              bool                     `json:"syncing,omitempty"`
	LastSyncMS           int64                    `json:"last_sync_ms,omitempty"`
	LastError            string                   `json:"last_error,omitempty"`
	ServerNeedsUpdate    bool                     `json:"server_needs_update,omitempty"`
	SecretsNeedsRecovery bool                     `json:"secrets_needs_recovery,omitempty"`
	SecretsConflict      bool                     `json:"secrets_conflict,omitempty"`
	Counts               ServerSyncCounts         `json:"counts"`
}

// ServerSyncFileMeta describes one synced Hub or MCP file in the server's manifest.
type ServerSyncFileMeta struct {
	Path      string `json:"path"`
	Category  string `json:"category"` // "agent_hub" or "mcp"
	XXH64     string `json:"xxh64,omitempty"`
	Size      int64  `json:"size,omitempty"`
	UpdatedMS int64  `json:"updated_ms"`
	Deleted   bool   `json:"deleted,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// ServerSyncSecretsMeta describes the zero-knowledge encrypted credential store mirrored on the server.
type ServerSyncSecretsMeta struct {
	Meta           hubstore.SyncMeta                `json:"meta"`
	IndexXXH64     string                           `json:"index_xxh64"`
	IndexSize      int64                            `json:"index_size"`
	IndexUpdatedMS int64                            `json:"index_updated_ms"`
	Blobs          map[string]hubstore.SyncBlobMeta `json:"blobs"`
	UpdatedBy      string                           `json:"updated_by,omitempty"`
}

// ServerSyncManifest is served by GET /v1/chat/seat-hub/sync/manifest on the Covey Server.
type ServerSyncManifest struct {
	Version int                           `json:"version"`
	Files   map[string]ServerSyncFileMeta `json:"files"`
	Secrets *ServerSyncSecretsMeta        `json:"secrets,omitempty"`
}

// ServerSyncFilePayload carries a synced file's content (or deletion tombstone) with XXH64.
type ServerSyncFilePayload struct {
	Path      string `json:"path"`
	XXH64     string `json:"xxh64,omitempty"`
	UpdatedMS int64  `json:"updated_ms"`
	Deleted   bool   `json:"deleted,omitempty"`
	Content   []byte `json:"content,omitempty"`
}

// ServerSyncSecretsIndexReply is served by GET /v1/chat/seat-hub/sync/secrets/index.
type ServerSyncSecretsIndexReply struct {
	Meta      hubstore.SyncMeta `json:"meta"`
	XXH64     string            `json:"xxh64"`
	UpdatedMS int64             `json:"updated_ms"`
	Data      []byte            `json:"data"`
}

// ServerSyncSecretsBlobReply is served by GET /v1/chat/seat-hub/sync/secrets/blob.
type ServerSyncSecretsBlobReply struct {
	ID    string `json:"id"`
	XXH64 string `json:"xxh64"`
	Data  []byte `json:"data"`
}

// ServerSyncSecretsPush uploads updated encrypted index and blobs to the Covey Server.
type ServerSyncSecretsPush struct {
	Meta           hubstore.SyncMeta `json:"meta"`
	IndexXXH64     string            `json:"index_xxh64"`
	IndexUpdatedMS int64             `json:"index_updated_ms"`
	IndexData      []byte            `json:"index_data"`
	Blobs          map[string][]byte `json:"blobs,omitempty"`
	KeepIDs        []string          `json:"keep_ids"`
}

type serverSyncClientRecord struct {
	Files        map[string]string `json:"files,omitempty"` // rel path -> last synced XXH64
	SecretsXXH64 string            `json:"secrets_xxh64,omitempty"`
	LastSyncMS   int64             `json:"last_sync_ms,omitempty"`
	LastError    string            `json:"last_error,omitempty"`
	NeedsUpdate  bool              `json:"needs_update,omitempty"`
	SecretsConfl bool              `json:"secrets_conflict,omitempty"`
}

type serverSyncRuntime struct {
	mu           sync.Mutex
	serverMu     sync.Mutex // guards STATE/agentchat/server-sync on the Covey Server
	runMu        sync.Mutex // serializes client sync runs
	syncing      bool
	dirty        bool
	lastAttempt  time.Time
	lastSyncMS   int64
	lastError    string
	needsUpdate  bool
	secretConfl  bool
	loadedRecord bool
}

func syncXXH64(b []byte) string { return fmt.Sprintf("%016x", xxhash.Sum64(b)) }

// ServerSyncConfig returns the device's current server-sync configuration.
func (m *Manager) ServerSyncConfig() ServerSyncConfig {
	return m.Settings().ServerSync
}

func (m *Manager) serverSyncDir() string {
	return filepath.Join(m.State, "agentchat", "server-sync")
}

func (m *Manager) serverSyncManifestPath() string {
	return filepath.Join(m.serverSyncDir(), "manifest.json")
}

func (m *Manager) serverSyncClientRecordPath() string {
	return filepath.Join(m.State, "agentchat", "server-sync-client.json")
}

func (m *Manager) loadClientSyncRecord() serverSyncClientRecord {
	var rec serverSyncClientRecord
	readJSON(m.serverSyncClientRecordPath(), &rec)
	if rec.Files == nil {
		rec.Files = map[string]string{}
	}
	return rec
}

func (m *Manager) saveClientSyncRecord(rec serverSyncClientRecord) {
	if rec.Files == nil {
		rec.Files = map[string]string{}
	}
	_ = os.MkdirAll(filepath.Dir(m.serverSyncClientRecordPath()), 0o700)
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	_ = fileutil.WriteAtomic(m.serverSyncClientRecordPath(), b, 0o600)
}

func (m *Manager) hubSyncRoot() string {
	return filepath.Join(m.hubPlaces().home, ".afzl-covey")
}

// syncFileCategory validates a relative path inside ~/.afzl-covey/ and returns its sync
// category ("agent_hub" or "mcp"), or "" if the path is not allowed.
func syncFileCategory(raw string) (rel string, category string) {
	rel = path.Clean(strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(raw)), "/"))
	if rel == "" || rel == "." || strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") {
		return "", ""
	}
	if rel == "AGENTS.md" {
		return rel, "agent_hub"
	}
	if rel == "mcp/servers.json" {
		return rel, "mcp"
	}
	dir, base := path.Split(rel)
	if (dir == "memories/" || dir == "guides/") &&
		base != "" && !strings.HasPrefix(base, ".") &&
		strings.HasSuffix(strings.ToLower(base), ".md") &&
		!strings.Contains(base, "/") {
		return rel, "agent_hub"
	}
	return "", ""
}

// --- Server-side mirror storage (runs on the Covey Server / Seat Hub) ---

func (m *Manager) loadServerSyncManifestLocked() ServerSyncManifest {
	mf := ServerSyncManifest{Version: 1, Files: map[string]ServerSyncFileMeta{}}
	readJSON(m.serverSyncManifestPath(), &mf)
	if mf.Version == 0 {
		mf.Version = 1
	}
	if mf.Files == nil {
		mf.Files = map[string]ServerSyncFileMeta{}
	}
	if mf.Secrets != nil && mf.Secrets.Blobs == nil {
		mf.Secrets.Blobs = map[string]hubstore.SyncBlobMeta{}
	}
	return mf
}

func (m *Manager) saveServerSyncManifestLocked(mf ServerSyncManifest) error {
	if err := os.MkdirAll(m.serverSyncDir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteAtomic(m.serverSyncManifestPath(), b, 0o600)
}

func (m *Manager) serverSyncFileDiskPath(rel string) string {
	return filepath.Join(m.serverSyncDir(), "files", filepath.FromSlash(rel))
}

func (m *Manager) serverSyncSecretsIndexPath() string {
	return filepath.Join(m.serverSyncDir(), "secrets", "index.enc")
}

func (m *Manager) serverSyncSecretsBlobPath(id string) string {
	return filepath.Join(m.serverSyncDir(), "secrets", "blobs", id+".enc")
}

func (m *Manager) serverSyncGetManifest() ServerSyncManifest {
	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	return m.loadServerSyncManifestLocked()
}

func (m *Manager) serverSyncReadFile(rawPath string) (ServerSyncFilePayload, error) {
	rel, cat := syncFileCategory(rawPath)
	if cat == "" {
		return ServerSyncFilePayload{}, fmt.Errorf("%w: unsupported sync file path", ErrBadRequest)
	}
	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	mf := m.loadServerSyncManifestLocked()
	meta, ok := mf.Files[rel]
	if !ok || meta.Deleted {
		return ServerSyncFilePayload{}, fmt.Errorf("%w: file not found", ErrNoSession)
	}
	b, err := os.ReadFile(m.serverSyncFileDiskPath(rel))
	if err != nil {
		return ServerSyncFilePayload{}, err
	}
	return ServerSyncFilePayload{
		Path:      rel,
		XXH64:     syncXXH64(b),
		UpdatedMS: meta.UpdatedMS,
		Content:   b,
	}, nil
}

func (m *Manager) serverSyncPutFile(peer string, req ServerSyncFilePayload) (ServerSyncFileMeta, error) {
	rel, cat := syncFileCategory(req.Path)
	if cat == "" {
		return ServerSyncFileMeta{}, fmt.Errorf("%w: unsupported sync file path", ErrBadRequest)
	}
	if !req.Deleted {
		if len(req.Content) > hubMaxFile {
			return ServerSyncFileMeta{}, fmt.Errorf("%w: synced file exceeds 1 MiB", ErrBadRequest)
		}
		if rel == "AGENTS.md" && len(req.Content) > hubRulesMaxBytes {
			return ServerSyncFileMeta{}, fmt.Errorf("%w: AGENTS.md exceeds 8 KiB limit", ErrBadRequest)
		}
		got := syncXXH64(req.Content)
		if req.XXH64 != "" && !strings.EqualFold(req.XXH64, got) {
			return ServerSyncFileMeta{}, fmt.Errorf("%w: XXH64 checksum mismatch", ErrBadRequest)
		}
		req.XXH64 = got
	}
	updatedMS := req.UpdatedMS
	if updatedMS <= 0 {
		updatedMS = time.Now().UnixMilli()
	}
	by := m.deviceNameSelf()
	if peer != "" {
		by = m.deviceName(peer)
	}

	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	mf := m.loadServerSyncManifestLocked()
	if old, ok := mf.Files[rel]; ok && old.UpdatedMS > updatedMS {
		return old, nil
	}
	disk := m.serverSyncFileDiskPath(rel)
	if req.Deleted {
		_ = os.Remove(disk)
		meta := ServerSyncFileMeta{
			Path:      rel,
			Category:  cat,
			UpdatedMS: updatedMS,
			Deleted:   true,
			UpdatedBy: by,
		}
		mf.Files[rel] = meta
		return meta, m.saveServerSyncManifestLocked(mf)
	}
	if err := os.MkdirAll(filepath.Dir(disk), 0o700); err != nil {
		return ServerSyncFileMeta{}, err
	}
	if err := fileutil.WriteAtomic(disk, req.Content, 0o600); err != nil {
		return ServerSyncFileMeta{}, err
	}
	meta := ServerSyncFileMeta{
		Path:      rel,
		Category:  cat,
		XXH64:     req.XXH64,
		Size:      int64(len(req.Content)),
		UpdatedMS: updatedMS,
		UpdatedBy: by,
	}
	mf.Files[rel] = meta
	return meta, m.saveServerSyncManifestLocked(mf)
}

func (m *Manager) serverSyncReadSecretsIndex() (ServerSyncSecretsIndexReply, error) {
	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	mf := m.loadServerSyncManifestLocked()
	if mf.Secrets == nil {
		return ServerSyncSecretsIndexReply{}, fmt.Errorf("%w: no synced credential store on server", ErrNoSession)
	}
	data, err := os.ReadFile(m.serverSyncSecretsIndexPath())
	if err != nil {
		return ServerSyncSecretsIndexReply{}, err
	}
	return ServerSyncSecretsIndexReply{
		Meta:      mf.Secrets.Meta,
		XXH64:     syncXXH64(data),
		UpdatedMS: mf.Secrets.IndexUpdatedMS,
		Data:      data,
	}, nil
}

func (m *Manager) serverSyncReadSecretsBlob(id string) (ServerSyncSecretsBlobReply, error) {
	if !hubstore.ValidBlobID(id) {
		return ServerSyncSecretsBlobReply{}, fmt.Errorf("%w: invalid blob id", ErrBadRequest)
	}
	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	data, err := os.ReadFile(m.serverSyncSecretsBlobPath(id))
	if err != nil {
		return ServerSyncSecretsBlobReply{}, err
	}
	return ServerSyncSecretsBlobReply{ID: id, XXH64: syncXXH64(data), Data: data}, nil
}

func (m *Manager) serverSyncPutSecrets(peer string, req ServerSyncSecretsPush) (ServerSyncSecretsMeta, error) {
	if !req.Meta.Valid() {
		return ServerSyncSecretsMeta{}, fmt.Errorf("%w: invalid credential store metadata", ErrBadRequest)
	}
	if len(req.IndexData) == 0 || len(req.IndexData) > hubMaxFile {
		return ServerSyncSecretsMeta{}, fmt.Errorf("%w: invalid encrypted index size", ErrBadRequest)
	}
	idxHash := syncXXH64(req.IndexData)
	if req.IndexXXH64 != "" && !strings.EqualFold(req.IndexXXH64, idxHash) {
		return ServerSyncSecretsMeta{}, fmt.Errorf("%w: index XXH64 checksum mismatch", ErrBadRequest)
	}
	for id, b := range req.Blobs {
		if !hubstore.ValidBlobID(id) {
			return ServerSyncSecretsMeta{}, fmt.Errorf("%w: invalid blob id %q", ErrBadRequest, id)
		}
		if len(b) > hubstore.MaxValue+4096 {
			return ServerSyncSecretsMeta{}, fmt.Errorf("%w: encrypted blob too large", ErrBadRequest)
		}
	}
	keep := map[string]bool{}
	for _, id := range req.KeepIDs {
		if !hubstore.ValidBlobID(id) {
			return ServerSyncSecretsMeta{}, fmt.Errorf("%w: invalid keep blob id", ErrBadRequest)
		}
		keep[id] = true
	}
	for id := range req.Blobs {
		keep[id] = true
	}

	by := m.deviceNameSelf()
	if peer != "" {
		by = m.deviceName(peer)
	}

	m.seatHub.sync.serverMu.Lock()
	defer m.seatHub.sync.serverMu.Unlock()
	mf := m.loadServerSyncManifestLocked()
	if mf.Secrets != nil {
		if !bytes.Equal(mf.Secrets.Meta.Pub, req.Meta.Pub) && len(mf.Secrets.Blobs) > 0 {
			return *mf.Secrets, fmt.Errorf("%w: %v", ErrConflict, hubstore.ErrSyncConflict)
		}
		if bytes.Equal(mf.Secrets.Meta.Pub, req.Meta.Pub) && mf.Secrets.IndexUpdatedMS > req.IndexUpdatedMS {
			return *mf.Secrets, nil
		}
	}

	if err := os.MkdirAll(filepath.Join(m.serverSyncDir(), "secrets", "blobs"), 0o700); err != nil {
		return ServerSyncSecretsMeta{}, err
	}
	blobsMeta := map[string]hubstore.SyncBlobMeta{}
	if mf.Secrets != nil && bytes.Equal(mf.Secrets.Meta.Pub, req.Meta.Pub) {
		for id, bm := range mf.Secrets.Blobs {
			if keep[id] {
				blobsMeta[id] = bm
			}
		}
	}
	nowMS := time.Now().UnixMilli()
	for id, b := range req.Blobs {
		if err := fileutil.WriteAtomic(m.serverSyncSecretsBlobPath(id), b, 0o600); err != nil {
			return ServerSyncSecretsMeta{}, err
		}
		blobsMeta[id] = hubstore.SyncBlobMeta{
			XXH64:     syncXXH64(b),
			Size:      int64(len(b)),
			UpdatedMS: nowMS,
		}
	}
	if err := fileutil.WriteAtomic(m.serverSyncSecretsIndexPath(), req.IndexData, 0o600); err != nil {
		return ServerSyncSecretsMeta{}, err
	}
	// Prune obsolete blobs on the server.
	if entries, err := os.ReadDir(filepath.Join(m.serverSyncDir(), "secrets", "blobs")); err == nil {
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".enc") {
				continue
			}
			id := strings.TrimSuffix(de.Name(), ".enc")
			if hubstore.ValidBlobID(id) && !keep[id] {
				_ = os.Remove(m.serverSyncSecretsBlobPath(id))
			}
		}
	}
	updatedMS := req.IndexUpdatedMS
	if updatedMS <= 0 {
		updatedMS = nowMS
	}
	sec := &ServerSyncSecretsMeta{
		Meta:           req.Meta,
		IndexXXH64:     idxHash,
		IndexSize:      int64(len(req.IndexData)),
		IndexUpdatedMS: updatedMS,
		Blobs:          blobsMeta,
		UpdatedBy:      by,
	}
	mf.Secrets = sec
	if err := m.saveServerSyncManifestLocked(mf); err != nil {
		return ServerSyncSecretsMeta{}, err
	}
	return *sec, nil
}

// --- Client-side sync engine ---

// kickServerSync marks local data dirty and triggers an asynchronous sync with the Covey Server.
func (m *Manager) kickServerSync() {
	if !m.onHubPolicy() || m.PeerJSON == nil || m.stopping.Load() {
		return
	}
	m.seatHub.sync.mu.Lock()
	m.seatHub.sync.dirty = true
	m.seatHub.sync.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		_ = m.SyncWithServer(ctx, false)
	}()
}

// syncWithServerPeriodic is called from watchHub whenever the Hub is reachable.
func (m *Manager) syncWithServerPeriodic(ctx context.Context) {
	if !m.onHubPolicy() || m.PeerJSON == nil {
		return
	}
	m.seatHub.sync.mu.Lock()
	dirty := m.seatHub.sync.dirty
	last := m.seatHub.sync.lastAttempt
	needsUpdate := m.seatHub.sync.needsUpdate
	m.seatHub.sync.mu.Unlock()
	wait := serverSyncEvery
	if needsUpdate {
		wait = serverSyncRetryWait
	}
	if !dirty && !last.IsZero() && time.Since(last) < wait {
		return
	}
	_ = m.SyncWithServer(ctx, false)
}

// SyncWithServer reconciles Agent Hub docs, MCP server registry and encrypted credential store
// with the configured Covey Server (Hub), honoring each category toggle in Settings.ServerSync.
func (m *Manager) SyncWithServer(ctx context.Context, force bool) error {
	hub := m.hubID()
	if hub == "" || hub == m.selfID() || m.PeerJSON == nil {
		return nil
	}
	cfg := m.ServerSyncConfig()
	if !cfg.AgentHubOn() && !cfg.MCPOn() && !cfg.SecretsOn() && !cfg.UnmeteredWiFiOn() {
		return nil
	}

	m.seatHub.sync.runMu.Lock()
	defer m.seatHub.sync.runMu.Unlock()

	m.seatHub.sync.mu.Lock()
	m.seatHub.sync.syncing = true
	m.seatHub.sync.lastAttempt = time.Now()
	m.seatHub.sync.dirty = false
	m.seatHub.sync.mu.Unlock()

	defer func() {
		m.seatHub.sync.mu.Lock()
		m.seatHub.sync.syncing = false
		m.seatHub.sync.mu.Unlock()
	}()

	if force && cfg.UnmeteredWiFiOn() {
		m.seatHub.pmu.Lock()
		m.seatHub.profilesSynced = time.Time{}
		m.seatHub.pmu.Unlock()
		m.syncHubProfileGroups(ctx)
	}

	if !cfg.AgentHubOn() && !cfg.MCPOn() && !cfg.SecretsOn() {
		now := time.Now().UnixMilli()
		m.recordServerSyncResult(now, "", false, false)
		return nil
	}

	var manifest ServerSyncManifest
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	err := m.PeerJSON(c, hub, http.MethodGet, Prefix+"/seat-hub/sync/manifest", nil, &manifest)
	cancel()
	if err != nil {
		needsUpd := isNotFoundSyncErr(err)
		msg := err.Error()
		if needsUpd {
			msg = fmt.Sprintf("Update Covey on %s to enable server sync", m.deviceName(hub))
		}
		m.recordServerSyncResult(0, msg, needsUpd, false)
		return err
	}
	if manifest.Files == nil {
		manifest.Files = map[string]ServerSyncFileMeta{}
	}

	rec := m.loadClientSyncRecord()
	var firstErr error
	secretConflict := false

	if cfg.AgentHubOn() || cfg.MCPOn() {
		if ferr := m.syncFilesWithServer(ctx, hub, cfg, manifest.Files, &rec); ferr != nil && firstErr == nil {
			firstErr = ferr
		}
	}
	if cfg.SecretsOn() {
		if serr := m.syncSecretsWithServer(ctx, hub, manifest.Secrets, &rec); serr != nil {
			if errors.Is(serr, hubstore.ErrSyncConflict) || strings.Contains(serr.Error(), hubstore.ErrSyncConflict.Error()) {
				secretConflict = true
			}
			if firstErr == nil {
				firstErr = serr
			}
		}
	}

	now := time.Now().UnixMilli()
	errMsg := ""
	if firstErr != nil {
		errMsg = firstErr.Error()
	} else {
		rec.LastSyncMS = now
	}
	rec.LastError = errMsg
	rec.NeedsUpdate = false
	rec.SecretsConfl = secretConflict
	m.saveClientSyncRecord(rec)
	m.recordServerSyncResult(rec.LastSyncMS, errMsg, false, secretConflict)
	return firstErr
}

func isNotFoundSyncErr(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "404") || strings.Contains(s, "not_found") || strings.Contains(s, "page not found")
}

func (m *Manager) recordServerSyncResult(lastSyncMS int64, errMsg string, needsUpdate, secretConflict bool) {
	m.seatHub.sync.mu.Lock()
	if lastSyncMS > 0 {
		m.seatHub.sync.lastSyncMS = lastSyncMS
	}
	m.seatHub.sync.lastError = errMsg
	m.seatHub.sync.needsUpdate = needsUpdate
	m.seatHub.sync.secretConfl = secretConflict
	m.seatHub.sync.loadedRecord = true
	m.seatHub.sync.mu.Unlock()
}

type localSyncFile struct {
	rel       string
	full      string
	category  string
	xxh64     string
	updatedMS int64
	content   []byte
}

func (m *Manager) scanLocalSyncFiles(cfg ServerSyncConfig) map[string]localSyncFile {
	out := map[string]localSyncFile{}
	root := m.hubSyncRoot()
	addFile := func(rel, cat string) {
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() > hubMaxFile {
			return
		}
		b, err := os.ReadFile(full)
		if err != nil {
			return
		}
		out[rel] = localSyncFile{
			rel:       rel,
			full:      full,
			category:  cat,
			xxh64:     syncXXH64(b),
			updatedMS: info.ModTime().UnixMilli(),
			content:   b,
		}
	}
	if cfg.AgentHubOn() {
		addFile("AGENTS.md", "agent_hub")
		for _, sub := range []string{"memories", "guides"} {
			entries, err := os.ReadDir(filepath.Join(root, sub))
			if err != nil {
				continue
			}
			for _, de := range entries {
				if de.IsDir() || strings.HasPrefix(de.Name(), ".") || !strings.HasSuffix(strings.ToLower(de.Name()), ".md") {
					continue
				}
				addFile(sub+"/"+de.Name(), "agent_hub")
			}
		}
	}
	if cfg.MCPOn() {
		addFile("mcp/servers.json", "mcp")
	}
	return out
}

func (m *Manager) syncFilesWithServer(ctx context.Context, hub string, cfg ServerSyncConfig, remote map[string]ServerSyncFileMeta, rec *serverSyncClientRecord) error {
	local := m.scanLocalSyncFiles(cfg)
	paths := map[string]bool{}
	for rel := range local {
		paths[rel] = true
	}
	for rel, rm := range remote {
		if (rm.Category == "agent_hub" && cfg.AgentHubOn()) || (rm.Category == "mcp" && cfg.MCPOn()) {
			if _, cat := syncFileCategory(rel); cat != "" {
				paths[rel] = true
			}
		}
	}
	var sorted []string
	for rel := range paths {
		sorted = append(sorted, rel)
	}
	sort.Strings(sorted)

	var firstErr error
	for _, rel := range sorted {
		loc, hasLoc := local[rel]
		rm, hasRem := remote[rel]
		prevHash := rec.Files[rel]

		switch {
		case hasLoc && (!hasRem || rm.Deleted):
			if hasRem && rm.Deleted && rm.UpdatedMS >= loc.updatedMS && prevHash != "" {
				// Deleted on another device after our copy: back up and remove locally.
				m.backupSyncFile(rel, loc.content)
				_ = os.Remove(loc.full)
				delete(rec.Files, rel)
				continue
			}
			// Push local file to server.
			if err := m.pushSyncFile(ctx, hub, loc); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			rec.Files[rel] = loc.xxh64

		case !hasLoc && hasRem && !rm.Deleted:
			if prevHash != "" && prevHash == rm.XXH64 {
				// File was previously synced here and then removed locally: propagate tombstone.
				c, cancel := context.WithTimeout(ctx, 15*time.Second)
				err := m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/sync/file", ServerSyncFilePayload{
					Path:      rel,
					UpdatedMS: time.Now().UnixMilli(),
					Deleted:   true,
				}, nil)
				cancel()
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				delete(rec.Files, rel)
				continue
			}
			// Pull file from server.
			if err := m.pullSyncFile(ctx, hub, rel, rm); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			rec.Files[rel] = rm.XXH64

		case hasLoc && hasRem && !rm.Deleted:
			if strings.EqualFold(loc.xxh64, rm.XXH64) {
				rec.Files[rel] = loc.xxh64
				continue
			}
			// Both exist and differ: prefer newer timestamp (or local if remote matches our last synced hash).
			localChanged := prevHash != "" && !strings.EqualFold(loc.xxh64, prevHash)
			remoteChanged := prevHash != "" && !strings.EqualFold(rm.XXH64, prevHash)
			pullRemote := false
			switch {
			case remoteChanged && !localChanged:
				pullRemote = true
			case localChanged && !remoteChanged:
				pullRemote = false
			default:
				pullRemote = rm.UpdatedMS > loc.updatedMS
			}
			if pullRemote {
				m.backupSyncFile(rel, loc.content)
				if err := m.pullSyncFile(ctx, hub, rel, rm); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				rec.Files[rel] = rm.XXH64
			} else {
				if err := m.pushSyncFile(ctx, hub, loc); err != nil {
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
				rec.Files[rel] = loc.xxh64
			}
		}
	}
	return firstErr
}

func (m *Manager) backupSyncFile(rel string, old []byte) {
	if len(old) == 0 {
		return
	}
	dst := filepath.Join(m.hubSyncRoot(), ".rollback",
		"server-sync-"+time.Now().UTC().Format("20060102T150405.000Z"),
		filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return
	}
	_ = os.WriteFile(dst, old, 0o600)
}

func (m *Manager) pushSyncFile(ctx context.Context, hub string, loc localSyncFile) error {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/sync/file", ServerSyncFilePayload{
		Path:      loc.rel,
		XXH64:     loc.xxh64,
		UpdatedMS: loc.updatedMS,
		Content:   loc.content,
	}, nil)
}

func (m *Manager) pullSyncFile(ctx context.Context, hub, rel string, expected ServerSyncFileMeta) error {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var payload ServerSyncFilePayload
	if err := m.PeerJSON(c, hub, http.MethodGet, Prefix+"/seat-hub/sync/file?path="+url.QueryEscape(rel), nil, &payload); err != nil {
		return err
	}
	got := syncXXH64(payload.Content)
	if payload.XXH64 != "" && !strings.EqualFold(payload.XXH64, got) {
		return errors.New("downloaded hub file failed XXH64 verification")
	}
	if expected.XXH64 != "" && !strings.EqualFold(expected.XXH64, got) {
		return errors.New("downloaded hub file XXH64 did not match manifest")
	}
	full := filepath.Join(m.hubSyncRoot(), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	if err := fileutil.WriteAtomic(full, payload.Content, 0o600); err != nil {
		return err
	}
	if payload.UpdatedMS > 0 {
		t := time.UnixMilli(payload.UpdatedMS)
		_ = os.Chtimes(full, t, t)
	}
	return nil
}

func (m *Manager) syncSecretsWithServer(ctx context.Context, hub string, remote *ServerSyncSecretsMeta, rec *serverSyncClientRecord) error {
	st := m.Secrets()
	loc, hasLoc, err := st.SyncSnapshot()
	if err != nil {
		return err
	}
	switch {
	case !hasLoc && remote == nil:
		return nil
	case hasLoc && remote == nil:
		if err := m.pushSecretsToServer(ctx, hub, st, loc, nil); err != nil {
			return err
		}
		rec.SecretsXXH64 = loc.IndexXXH64
		return nil
	case !hasLoc && remote != nil:
		if err := m.pullSecretsFromServer(ctx, hub, st, nil, remote); err != nil {
			return err
		}
		rec.SecretsXXH64 = remote.IndexXXH64
		return nil
	}

	// Both local and remote stores exist.
	if !bytes.Equal(loc.Meta.Pub, remote.Meta.Pub) {
		// If local store is empty and server has credentials, adopt the server's store cleanly.
		if len(loc.Blobs) == 0 && len(remote.Blobs) > 0 {
			if err := m.pullSecretsFromServer(ctx, hub, st, &loc, remote); err != nil {
				return err
			}
			rec.SecretsXXH64 = remote.IndexXXH64
			return nil
		}
		return hubstore.ErrSyncConflict
	}

	// Same cryptographic store (same Pub): check if index & blob hashes already match.
	if strings.EqualFold(loc.IndexXXH64, remote.IndexXXH64) && syncBlobsEqual(loc.Blobs, remote.Blobs) {
		rec.SecretsXXH64 = loc.IndexXXH64
		return nil
	}

	localChanged := rec.SecretsXXH64 != "" && !strings.EqualFold(loc.IndexXXH64, rec.SecretsXXH64)
	remoteChanged := rec.SecretsXXH64 != "" && !strings.EqualFold(remote.IndexXXH64, rec.SecretsXXH64)
	pullRemote := false
	switch {
	case remoteChanged && !localChanged:
		pullRemote = true
	case localChanged && !remoteChanged:
		pullRemote = false
	default:
		pullRemote = remote.IndexUpdatedMS > loc.IndexUpdatedMS
	}
	if pullRemote {
		if err := m.pullSecretsFromServer(ctx, hub, st, &loc, remote); err != nil {
			return err
		}
		rec.SecretsXXH64 = remote.IndexXXH64
		return nil
	}
	if err := m.pushSecretsToServer(ctx, hub, st, loc, remote); err != nil {
		return err
	}
	rec.SecretsXXH64 = loc.IndexXXH64
	return nil
}

func syncBlobsEqual(a, b map[string]hubstore.SyncBlobMeta) bool {
	if len(a) != len(b) {
		return false
	}
	for id, ma := range a {
		mb, ok := b[id]
		if !ok || !strings.EqualFold(ma.XXH64, mb.XXH64) {
			return false
		}
	}
	return true
}

func (m *Manager) pushSecretsToServer(ctx context.Context, hub string, st *hubstore.Store, loc hubstore.SyncSnapshot, remote *ServerSyncSecretsMeta) error {
	idxBytes, idxHash, err := st.ReadSyncIndex()
	if err != nil {
		return err
	}
	uploadBlobs := map[string][]byte{}
	keepIDs := make([]string, 0, len(loc.Blobs))
	for id, bm := range loc.Blobs {
		keepIDs = append(keepIDs, id)
		if remote != nil {
			if rbm, ok := remote.Blobs[id]; ok && strings.EqualFold(rbm.XXH64, bm.XXH64) {
				continue // server already holds this exact encrypted blob
			}
		}
		b, _, err := st.ReadSyncBlob(id)
		if err != nil {
			return err
		}
		uploadBlobs[id] = b
	}
	sort.Strings(keepIDs)
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return m.PeerJSON(c, hub, http.MethodPost, Prefix+"/seat-hub/sync/secrets", ServerSyncSecretsPush{
		Meta:           loc.Meta,
		IndexXXH64:     idxHash,
		IndexUpdatedMS: loc.IndexUpdatedMS,
		IndexData:      idxBytes,
		Blobs:          uploadBlobs,
		KeepIDs:        keepIDs,
	}, nil)
}

func (m *Manager) pullSecretsFromServer(ctx context.Context, hub string, st *hubstore.Store, loc *hubstore.SyncSnapshot, remote *ServerSyncSecretsMeta) error {
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	var idxReply ServerSyncSecretsIndexReply
	err := m.PeerJSON(c, hub, http.MethodGet, Prefix+"/seat-hub/sync/secrets/index", nil, &idxReply)
	cancel()
	if err != nil {
		return err
	}
	if !strings.EqualFold(syncXXH64(idxReply.Data), remote.IndexXXH64) {
		return errors.New("downloaded credential index failed XXH64 verification")
	}

	newBlobs := map[string][]byte{}
	keepIDs := map[string]bool{}
	for id, rbm := range remote.Blobs {
		keepIDs[id] = true
		if loc != nil {
			if lbm, ok := loc.Blobs[id]; ok && strings.EqualFold(lbm.XXH64, rbm.XXH64) {
				continue // already have this exact encrypted blob locally
			}
		}
		bc, bcancel := context.WithTimeout(ctx, 20*time.Second)
		var blobReply ServerSyncSecretsBlobReply
		berr := m.PeerJSON(bc, hub, http.MethodGet, Prefix+"/seat-hub/sync/secrets/blob?id="+url.QueryEscape(id), nil, &blobReply)
		bcancel()
		if berr != nil {
			return berr
		}
		if !strings.EqualFold(syncXXH64(blobReply.Data), rbm.XXH64) {
			return fmt.Errorf("downloaded credential blob %s failed XXH64 verification", id)
		}
		newBlobs[id] = blobReply.Data
	}

	return st.ApplySync(idxReply.Meta, idxReply.Data, remote.IndexXXH64, remote.IndexUpdatedMS, newBlobs, keepIDs)
}

// ServerSyncStatus returns the device's current server-sync configuration, server reachability
// and counts for Global Settings → Sync.
func (m *Manager) ServerSyncStatus() ServerSyncStatus {
	cfg := m.ServerSyncConfig()
	hs := m.HubState()

	m.seatHub.sync.mu.Lock()
	if !m.seatHub.sync.loadedRecord {
		rec := m.loadClientSyncRecord()
		m.seatHub.sync.lastSyncMS = rec.LastSyncMS
		m.seatHub.sync.lastError = rec.LastError
		m.seatHub.sync.needsUpdate = rec.NeedsUpdate
		m.seatHub.sync.secretConfl = rec.SecretsConfl
		m.seatHub.sync.loadedRecord = true
	}
	syncing := m.seatHub.sync.syncing
	lastSyncMS := m.seatHub.sync.lastSyncMS
	lastError := m.seatHub.sync.lastError
	needsUpdate := m.seatHub.sync.needsUpdate
	secretConfl := m.seatHub.sync.secretConfl
	m.seatHub.sync.mu.Unlock()

	st := ServerSyncStatus{
		Config:            cfg.Resolved(),
		Server:            hs.Serving,
		ServerOnline:      hs.Serving != nil && (!hs.Down || hs.IsHub),
		IsSelf:            hs.IsHub,
		Syncing:           syncing,
		LastSyncMS:        lastSyncMS,
		LastError:         lastError,
		ServerNeedsUpdate: needsUpdate,
		SecretsConflict:   secretConfl,
	}
	if st.Server == nil {
		st.Server = hs.Hub
	}

	if hs.IsHub {
		mf := m.serverSyncGetManifest()
		for _, f := range mf.Files {
			if f.Deleted {
				continue
			}
			switch f.Category {
			case "agent_hub":
				st.Counts.AgentHubFiles++
			case "mcp":
				st.Counts.MCPFiles++
			}
		}
		if mf.Secrets != nil {
			st.Counts.SecretBlobs = len(mf.Secrets.Blobs)
		}
		if m.GetFreeWiFi != nil {
			list, _ := m.GetFreeWiFi()
			st.Counts.UnmeteredWiFi = len(list)
		}
		return st
	}

	allOn := ServerSyncConfig{}
	files := m.scanLocalSyncFiles(allOn)
	for _, f := range files {
		switch f.category {
		case "agent_hub":
			st.Counts.AgentHubFiles++
		case "mcp":
			st.Counts.MCPFiles++
		}
	}
	secStatus := m.Secrets().Status()
	st.SecretsNeedsRecovery = secStatus.NeedsRecovery
	if snap, ok, err := m.Secrets().SyncSnapshot(); err == nil && ok {
		st.Counts.SecretBlobs = len(snap.Blobs)
	}
	if m.GetFreeWiFi != nil {
		list, _ := m.GetFreeWiFi()
		st.Counts.UnmeteredWiFi = len(list)
	}
	return st
}

// UpdateServerSyncConfig updates per-category auto-sync switches in settings.json.
func (m *Manager) UpdateServerSyncConfig(req ServerSyncConfig) (ServerSyncStatus, error) {
	s := m.Settings()
	if req.AgentHub != nil {
		v := *req.AgentHub
		s.ServerSync.AgentHub = &v
	}
	if req.MCP != nil {
		v := *req.MCP
		s.ServerSync.MCP = &v
	}
	if req.Secrets != nil {
		v := *req.Secrets
		s.ServerSync.Secrets = &v
	}
	if req.UnmeteredWiFi != nil {
		v := *req.UnmeteredWiFi
		s.ServerSync.UnmeteredWiFi = &v
	}
	if err := m.SaveSettings(s); err != nil {
		return ServerSyncStatus{}, err
	}
	m.kickServerSync()
	return m.ServerSyncStatus(), nil
}

func (m *Manager) serverSyncRoutes(mux *http.ServeMux) {
	// Server-side endpoints served by the Covey Server / Seat Hub (paired devices reach them
	// under /v1/chat/seat-hub/sync/... with Terminal & commands grant).
	mux.HandleFunc("GET "+Prefix+"/seat-hub/sync/manifest", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.serverSyncGetManifest())
	})
	mux.HandleFunc("GET "+Prefix+"/seat-hub/sync/file", func(w http.ResponseWriter, r *http.Request) {
		p, err := m.serverSyncReadFile(r.URL.Query().Get("path"))
		reply(w, p, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/sync/file", func(w http.ResponseWriter, r *http.Request) {
		var req ServerSyncFilePayload
		if err := httputil.DecodeJSON(r, 2<<20, &req); err != nil {
			fail(w, errors.Join(ErrBadRequest, err))
			return
		}
		meta, err := m.serverSyncPutFile(r.Header.Get(PeerHeader), req)
		reply(w, meta, err)
	})
	mux.HandleFunc("GET "+Prefix+"/seat-hub/sync/secrets/index", func(w http.ResponseWriter, r *http.Request) {
		rep, err := m.serverSyncReadSecretsIndex()
		reply(w, rep, err)
	})
	mux.HandleFunc("GET "+Prefix+"/seat-hub/sync/secrets/blob", func(w http.ResponseWriter, r *http.Request) {
		rep, err := m.serverSyncReadSecretsBlob(r.URL.Query().Get("id"))
		reply(w, rep, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/sync/secrets", func(w http.ResponseWriter, r *http.Request) {
		var req ServerSyncSecretsPush
		if err := httputil.DecodeJSON(r, 8<<20, &req); err != nil {
			fail(w, errors.Join(ErrBadRequest, err))
			return
		}
		meta, err := m.serverSyncPutSecrets(r.Header.Get(PeerHeader), req)
		reply(w, meta, err)
	})

	// Local settings & trigger endpoints used by Global Settings → Sync.
	mux.HandleFunc("GET "+Prefix+"/server-sync", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.ServerSyncStatus())
	})
	mux.HandleFunc("PUT "+Prefix+"/server-sync", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		var req ServerSyncConfig
		if !decode(w, r, &req) {
			return
		}
		st, err := m.UpdateServerSyncConfig(req)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"/server-sync/now", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return
		}
		_ = m.SyncWithServer(r.Context(), true)
		send(w, m.ServerSyncStatus())
	})
}
