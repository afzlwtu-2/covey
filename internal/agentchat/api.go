// HTTP API for agent chats (`/v1/chat/…`), served on the app's private Unix socket and, for paired devices with Terminal and commands, over Covey's mTLS link.
package agentchat

import (
	"context"
	"covey/internal/httputil"
	"covey/internal/opgrant"
	"covey/internal/sysstats"
	"covey/internal/transcribe"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Prefix is where the API lives.
const Prefix = "/v1/chat"

// PeerHeader carries the paired device a request came from (set by Covey's mTLS server, never
// by a client); requests without it come from this device's app.
const PeerHeader = "X-Covey-Peer"

// HubAccessHeader carries a paired device's Agent Hub level (names, read or manage), set
// by the mTLS server next to PeerHeader.
const HubAccessHeader = "X-Covey-Hub-Access"

// Handler serves the API. Callers check who may use it before handing requests over.
// Clients add active=1 while their window is in front and active=0 while it is not, so
// notifications know where the owner is (Manager.attention).
func (m *Manager) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+Prefix, m.apiOverview)
	m.feedbackRoutes(mux)
	m.projectNewRoutes(mux)
	m.transferRoutes(mux)
	mux.HandleFunc("PUT "+Prefix+"/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Workspaces []string `json:"workspaces"`
		}
		if !decode(w, r, &req) {
			return
		}
		ws, err := m.SaveWorkspaces(req.Workspaces)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"workspaces": ws})
	})
	mux.HandleFunc("PUT "+Prefix+"/folders/pinned", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Folders []string `json:"folders"`
		}
		if !decode(w, r, &req) {
			return
		}
		pinned, err := m.SavePinnedFolders(req.Folders)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"pinned_folders": pinned})
	})
	mux.HandleFunc("POST "+Prefix+"/folders/pin", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path   string `json:"path"`
			Pinned bool   `json:"pinned"`
		}
		if !decode(w, r, &req) {
			return
		}
		pinned, err := m.TogglePinFolder(req.Path, req.Pinned)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"pinned_folders": pinned})
	})
	mux.HandleFunc("POST "+Prefix+"/folders/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path  string `json:"path"`
			Quick bool   `json:"quick"`
		}
		if !decode(w, r, &req) {
			return
		}
		n, err := m.DeleteFolderChats(req.Path, req.Quick)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"deleted": n})
	})
	mux.HandleFunc("PUT "+Prefix+"/profile-groups", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Groups []string `json:"groups"`
		}
		if !decode(w, r, &req) {
			return
		}
		gs, err := m.SaveProfileGroups(req.Groups)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"profile_groups": gs})
	})
	mux.HandleFunc("POST "+Prefix+"/accounts/group", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
			Account  string `json:"account"`
			Group    string `json:"group"`
		}
		if !decode(w, r, &req) {
			return
		}
		g, gs, err := m.SetAccountGroup(req.Provider, req.Account, req.Group)
		if err != nil {
			fail(w, err)
			return
		}
		send(w, map[string]any{"group": g, "profile_groups": gs})
	})
	// The app pings while its owner uses it, so chats alert this device alone (NoteHere below).
	mux.HandleFunc("POST "+Prefix+"/here", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]bool{"here": r.Header.Get(PeerHeader) == "" && r.URL.Query().Get("active") == "1"})
	})
	mux.HandleFunc("GET "+Prefix+"/history", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.History(r.URL.Query().Get("provider"), r.URL.Query().Get("refresh") == "1"))
	})
	// The models one profile offers, asked from its agent when Covey has no current list.
	mux.HandleFunc("GET "+Prefix+"/models", func(w http.ResponseWriter, r *http.Request) {
		k, err := m.ModelsOf(r.Context(), r.URL.Query().Get("provider"), r.URL.Query().Get("account"))
		reply(w, k, err)
	})
	mux.HandleFunc("GET "+Prefix+"/quota", func(w http.ResponseWriter, r *http.Request) {
		// Other devices get the readout this device keeps (at most QuotaEvery old while anyone
		// looks); only its own app's refresh asks the agents again.
		refresh := r.URL.Query().Get("refresh") == "1" && r.Header.Get(PeerHeader) == ""
		m.WantQuota()
		// since=<seq>&wait=<seconds>: answer once a readout newer than seq exists, so a device
		// showing these limits updates when this one reads them again.
		if since, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil && !refresh {
			wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
			m.WaitQuota(r.Context(), since, time.Duration(min(max(wait, 0), 90))*time.Second)
			m.WantQuota()
		}
		if r.URL.Query().Get("accounts") == "1" {
			// One entry per sign-in, as the Agents tab shows them.
			q := m.AccountQuotas(refresh)
			send(w, map[string]any{"quotas": q, "seq": m.QuotaSeq(), "profile_groups": m.ProfileGroups()})
			return
		}
		q := m.Quotas(refresh)
		send(w, map[string]any{"quotas": q, "seq": m.QuotaSeq()})
	})
	// The CPU, RAM and GPU use of the device chats run on, for the chat screen's empty
	// message box; need=cpu,ram,gpu skips the other parts. Every viewer shares one sample.
	mux.Handle("GET "+Prefix+"/system", m.SystemStats())
	mux.HandleFunc("GET "+Prefix+"/dirs", m.apiDirs)
	// New chat's folder picker: create a folder (and missing parents) to start a chat in.
	mux.HandleFunc("POST "+Prefix+"/dirs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		dir, err := makeChatDir(req.Path, req.Name)
		if err != nil {
			fail(w, err)
			return
		}
		q := r.URL.Query()
		q.Set("path", dir)
		r.URL.RawQuery = q.Encode()
		m.apiDirs(w, r)
	})
	// The Agent Hub: rules, memories, guides, sessions, MCP servers and credential names.
	mux.HandleFunc("GET "+Prefix+"/hub", func(w http.ResponseWriter, r *http.Request) {
		hub := m.Hub()
		hub.CanUnlockStore = r.Header.Get(PeerHeader) == "" || r.Header.Get(HubAccessHeader) == "manage"
		send(w, hub)
	})
	m.secretRoutes(mux)
	m.migrateRoutes(mux)
	m.hubMCPRoutes(mux)
	m.operatorRoutes(mux)
	m.askRoutes(mux)
	m.childRoutes(mux)
	m.compactLimitRoutes(mux)
	m.requestRoutes(mux)
	m.operatorGrantRoutes(mux)
	m.hubEditRoutes(mux)
	m.terminalRoutes(mux)
	m.cliRoutes(mux)
	mux.HandleFunc("GET "+Prefix+"/hub/file", func(w http.ResponseWriter, r *http.Request) {
		f, err := m.HubMarkdown(r.URL.Query().Get("path"))
		reply(w, f, err)
	})
	// Folders whose path matches ?q= (zoxide-style words), the most used first.
	mux.HandleFunc("GET "+Prefix+"/dirs/find", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"folders": m.FindFolders(r.Context(), r.URL.Query().Get("q"), 30)})
	})
	mux.HandleFunc("GET "+Prefix+"/accounts", func(w http.ResponseWriter, r *http.Request) {
		mode, source := m.DeviceMode()
		set := m.Settings()
		set.Logins = m.logins(set)
		m.WantQuota()
		send(w, map[string]any{"accounts": m.Accounts(r.URL.Query().Get("refresh") == "1" && r.Header.Get(PeerHeader) == ""), "settings": set,
			"mode": mode, "mode_source": source, "smoke": m.SmokeResults(),
			"smoke_enabled": set.SmokeEnabled(), "warmups_enabled": set.WarmupsEnabled(),
			"profile_groups": m.ProfileGroups(), "read_holder": m.assignmentHub(), "stuck": m.StuckReport()})
	})
	mux.HandleFunc("POST "+Prefix+"/accounts/warmup", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
			Account  string `json:"account"`
		}
		if !decode(w, r, &req) {
			return
		}
		reply(w, map[string]string{"status": "started"}, m.WarmupNow(req.Provider, req.Account))
	})
	// Sign-ins held by Covey (provider agy, claude or codex; agy when missing): start returns
	// the URL (and Codex's one-time code), the pasted code (or, for Codex, nothing) finishes it.
	mux.HandleFunc("POST "+Prefix+"/accounts/agy-login", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
			Account  string `json:"account"`
			Again    bool   `json:"again"`
			// SeatOf signs in another seat of that sign-in's account (seats.go).
			SeatOf *string `json:"seat_of"`
		}
		if !decode(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		if req.SeatOf != nil {
			l, err := m.StartSeat(func(name string) (AgyLogin, error) {
				return m.StartSignin(ctx, req.Provider, name, false)
			}, firstNonEmpty(req.Provider, "agy"), strings.TrimSpace(*req.SeatOf))
			reply(w, l, err)
			return
		}
		l, err := m.StartSignin(ctx, req.Provider, strings.TrimSpace(req.Account), req.Again)
		reply(w, l, err)
	})
	mux.HandleFunc("POST "+Prefix+"/accounts/agy-login/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		if !decode(w, r, &req) {
			return
		}
		a, err := m.FinishAgyLogin(r.Context(), r.PathValue("id"), req.Code)
		reply(w, a, err)
	})
	mux.HandleFunc("DELETE "+Prefix+"/accounts/agy-login/{id}", func(w http.ResponseWriter, r *http.Request) {
		m.CancelAgyLogin(r.PathValue("id"))
		send(w, map[string]string{"status": "cancelled"})
	})
	mux.HandleFunc("DELETE "+Prefix+"/accounts/{provider}/{account}", func(w http.ResponseWriter, r *http.Request) {
		err := m.RemoveSignin(r.PathValue("provider"), r.PathValue("account"))
		if err == nil {
			_ = m.setSeat(r.PathValue("provider"), r.PathValue("account"), seatMeta{})
		}
		reply(w, map[string]string{"status": "removed"}, err)
	})
	// The sign-in new terminals on this device use ("" is the agent's default).
	mux.HandleFunc("POST "+Prefix+"/signins/use", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
			Name     string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		reply(w, map[string]any{"terminal": m.terminalChoice()}, m.UseInTerminal(req.Provider, req.Name))
	})
	mux.HandleFunc("POST "+Prefix+"/signins/import-aisw", func(w http.ResponseWriter, r *http.Request) {
		res, err := m.ImportAisw()
		reply(w, res, err)
	})
	m.holdBorrowRoutes(mux)
	m.custodyRoutes(mux)
	m.serverSyncRoutes(mux)
	m.chatCredentialRoutes(mux)
	m.projectRoutes(mux)
	// Lending sign-ins to the owner's other devices (lend.go).
	mux.HandleFunc("GET "+Prefix+"/seat-hub", func(w http.ResponseWriter, r *http.Request) {
		send(w, m.HubState())
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub", func(w http.ResponseWriter, r *http.Request) {
		var req HubSet
		if !decode(w, r, &req) {
			return
		}
		if r.Header.Get(PeerHeader) != "" {
			req.Announced = true // a paired device tells this one; it does not repeat it
		}
		st, err := m.SetHub(r.Context(), req)
		reply(w, st, err)
	})
	mux.HandleFunc("POST "+Prefix+"/seat-hub/mirror", func(w http.ResponseWriter, r *http.Request) {
		var req SeatMirror
		if decode(w, r, &req) {
			reply(w, struct{}{}, m.ReceiveMirror(r.Header.Get(PeerHeader), req))
		}
	})
	mux.HandleFunc("GET "+Prefix+"/signins/lendable", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"lendable": m.Lendables()})
	})
	mux.HandleFunc("POST "+Prefix+"/signins/{provider}/{name}/lend", func(w http.ResponseWriter, r *http.Request) {
		var req LendRequest
		if !decode(w, r, &req) {
			return
		}
		peer := r.Header.Get(PeerHeader)
		name := peer
		if m.PeerName != nil && peer != "" {
			name = firstNonEmpty(m.PeerName(peer), peer)
		}
		if req.Action == "hold" && req.Assign {
			if err := m.releaseForAssignment(r.Context(), r.PathValue("provider"), r.PathValue("name"), peer, req); err != nil {
				fail(w, err)
				return
			}
		}
		rep, err := m.Lend(r.PathValue("provider"), r.PathValue("name"), peer, name, req)
		reply(w, rep, err)
	})
	mux.HandleFunc("DELETE "+Prefix+"/signins/{provider}/{name}/lease", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, fmt.Errorf("%w: only this device takes its sign-in back", ErrBadRequest))
			return
		}
		reply(w, map[string]string{"status": "taken back"}, m.TakeBack(r.PathValue("provider"), r.PathValue("name")))
	})
	mux.HandleFunc("POST "+Prefix+"/alert-answer", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Agent  string `json:"agent"`
			Option string `json:"option"`
			Text   string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		reply(w, map[string]string{"status": "sent"}, m.AlertAnswer(req.Agent, req.Option, req.Text))
	})
	mux.HandleFunc("GET "+Prefix+"/settings", func(w http.ResponseWriter, r *http.Request) {
		set := m.Settings()
		set.Logins = m.logins(set) // with the ones found on this device (detected: true)
		send(w, set)
	})
	mux.HandleFunc("GET "+Prefix+"/smoke", func(w http.ResponseWriter, r *http.Request) { send(w, m.SmokeResults()) })
	mux.HandleFunc("GET "+Prefix+"/stuck", func(w http.ResponseWriter, r *http.Request) {
		rep := m.StuckReport()
		if q := r.URL.Query(); q.Get("session") != "" {
			rep.Session = m.CLIStuck(q.Get("agent"), q.Get("session"))
		}
		send(w, rep)
	})
	mux.HandleFunc("POST "+Prefix+"/stuck/observe", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) != "" {
			httputil.WriteError(w, http.StatusForbidden, "local_only", "only this device's terminals report tool calls")
			return
		}
		var c CLIToolCall
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&c); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		send(w, m.ObserveCLI(c))
	})
	mux.HandleFunc("POST "+Prefix+"/smoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Provider string `json:"provider"`
		}
		if !decode(w, r, &req) {
			return
		}
		if _, err := m.provider(req.Provider); err != nil {
			reply(w, nil, err)
			return
		}
		go m.RunSmoke(context.Background(), req.Provider)
		send(w, map[string]string{"status": "started"})
	})
	mux.HandleFunc("POST "+Prefix+"/settings", func(w http.ResponseWriter, r *http.Request) {
		var req Settings
		if !decode(w, r, &req) {
			return
		}
		reply(w, m.Settings(), m.SaveSettings(req))
	})
	// Voice messages (Live mode's Roman Urdu): Gemini with this device's own key.
	mux.HandleFunc("GET "+Prefix+"/transcribe", func(w http.ResponseWriter, r *http.Request) {
		send(w, map[string]any{"available": transcribe.Available() || m.geminiKey() != ""})
	})
	mux.HandleFunc("POST "+Prefix+"/transcribe", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Audio    string `json:"audio"` // base64
			MIME     string `json:"mime"`
			Language string `json:"language"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, transcribe.MaxAudio*4/3+4096)).Decode(&req); err != nil {
			fail(w, errors.Join(ErrBadRequest, err))
			return
		}
		audio, err := base64.StdEncoding.DecodeString(req.Audio)
		if err != nil {
			fail(w, errors.Join(ErrBadRequest, err))
			return
		}
		text, err := transcribe.Transcribe(r.Context(), transcribe.Request{Audio: audio, MIME: req.MIME, Language: req.Language, Key: m.geminiKey()})
		if errors.Is(err, transcribe.ErrNoKey) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "no_transcribe_key", "message": err.Error()})
			return
		}
		reply(w, map[string]string{"text": text}, err)
	})
	mux.HandleFunc("GET "+Prefix+"/mode", func(w http.ResponseWriter, r *http.Request) {
		mode, source := m.DeviceMode()
		send(w, map[string]string{"mode": mode, "source": source})
	})
	mux.HandleFunc("POST "+Prefix+"/mode", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode string `json:"mode"`
		}
		if !decode(w, r, &req) {
			return
		}
		err := m.SetDeviceMode(req.Mode)
		mode, source := m.DeviceMode()
		reply(w, map[string]string{"mode": mode, "source": source}, err)
	})
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/mcp", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.MCP(r.PathValue("id"))
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/mcp", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if !decode(w, r, &req) {
			return
		}
		list, err := m.SetMCP(r.PathValue("id"), req.Name, req.Enabled)
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions", func(w http.ResponseWriter, r *http.Request) {
		var req CreateRequest
		if !decode(w, r, &req) {
			return
		}
		req.origin = r.Header.Get(PeerHeader)
		info, err := m.Create(req)
		if err == nil {
			m.keepOperatorGrant(info.ID, req.origin, r.Header.Get(opgrant.Header))
			m.rememberChoices(req)
		}
		info.Mine = info.Origin != ""
		reply(w, info, err)
	})
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		wait = min(max(wait, 0), 55)
		watching := r.URL.Query().Get("active") != "0" // older clients send nothing
		focus := r.URL.Query().Get("focus") == "1"
		// keep=<n>: a reset sends only the last n items (remote devices save data; older ones
		// load from /items when the owner asks).
		keep, _ := strconv.Atoi(r.URL.Query().Get("keep"))
		ev := s.EventsPage(r.Context(), after, time.Duration(wait)*time.Second, watching, focus, keep)
		if ev.Info != nil {
			ev.Info.AccountLabel = m.accountLabel(*ev.Info)
		}
		send(w, ev)
	})
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/items", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		messages, _ := strconv.Atoi(r.URL.Query().Get("messages"))
		items, more := s.BeforePage(r.URL.Query().Get("before"), limit, r.URL.Query().Get("focus") == "1", messages)
		send(w, map[string]any{"items": items, "more": more})
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/prompt", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text  string   `json:"text"`
			Files []string `json:"files"`
			Now   bool     `json:"now"` // stop the running turn so the agent reads it next
		}
		if !decode(w, r, &req) {
			return
		}
		m.NoteOperator(r.PathValue("id"), r.Header.Get(PeerHeader))
		m.keepOperatorGrant(r.PathValue("id"), r.Header.Get(PeerHeader), r.Header.Get(opgrant.Header))
		reply(w, map[string]string{"status": "sent"}, m.PromptFiles(r.PathValue("id"), req.Text, req.Files, req.Now))
	})
	// A queued message the agent has not read: edit its text, withdraw it or send it now.
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/queued/{item}", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text   string `json:"text"`
			Remove bool   `json:"remove"`
			Now    bool   `json:"now"`
		}
		if !decode(w, r, &req) {
			return
		}
		it, err := m.EditQueued(r.PathValue("id"), r.PathValue("item"), req.Text, req.Remove, req.Now)
		reply(w, it, err)
	})
	// The owner's file for the next message: the body is the file, ?name= its name.
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
		a, err := m.Attach(r.PathValue("id"), r.URL.Query().Get("name"), r.Body)
		reply(w, a, err)
	})
	// An attached file's bytes (the app shows sent images).
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Get(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		a, err := s.attachment(r.URL.Query().Get("path"))
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", a.Mime)
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, a.Path)
	})
	// A Markdown file the chat names (the app's viewer opens it).
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/markdown", func(w http.ResponseWriter, r *http.Request) {
		f, err := m.SessionMarkdown(r.PathValue("id"), r.URL.Query().Get("path"))
		reply(w, f, err)
	})
	// Files and folders in the chat's folder for an @ mention.
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.Files(r.PathValue("id"), r.URL.Query().Get("q"))
		if list == nil {
			list = []FileMatch{}
		}
		reply(w, map[string]any{"files": list}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var a Answer
		if !decode(w, r, &a) {
			return
		}
		reply(w, map[string]string{"status": "answered"}, m.Answer(r.PathValue("id"), a))
	})
	// The processes the chat started (shells, browsers, servers, zombies) and their use.
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/processes", func(w http.ResponseWriter, r *http.Request) {
		u, err := m.Processes(r.PathValue("id"))
		reply(w, u, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/processes/stop", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PID   int    `json:"pid"`
			Start uint64 `json:"start_ticks"`
		}
		if !decode(w, r, &req) {
			return
		}
		u, err := m.StopProcess(r.PathValue("id"), req.PID, req.Start)
		reply(w, u, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/typing", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"status": "ok"}, m.OwnerTyping(r.PathValue("id")))
	})
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/alerts", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.ChatAlerts(r.PathValue("id"), r.Header.Get(PeerHeader))
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/alerts", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Device string `json:"device"`
			On     bool   `json:"on"`
		}
		if !decode(w, r, &req) {
			return
		}
		list, err := m.SetChatAlert(r.PathValue("id"), r.Header.Get(PeerHeader), req.Device, req.On)
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		var req ConfigRequest
		if !decode(w, r, &req) {
			return
		}
		info, err := m.Configure(r.PathValue("id"), req)
		if err == nil {
			m.rememberConfig(info, req)
		}
		reply(w, info, err)
	})
	action := func(name string, fn func(string) error) {
		mux.HandleFunc("POST "+Prefix+"/sessions/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
			reply(w, map[string]string{"status": "ok"}, fn(r.PathValue("id")))
		})
	}
	mux.HandleFunc("GET "+Prefix+"/sessions/{id}/instructions", func(w http.ResponseWriter, r *http.Request) {
		list, err := m.Instructions(r.PathValue("id"))
		reply(w, list, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/loop-done", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength != 0 && !decode(w, r, &req) {
			return
		}
		info, err := m.LoopDone(r.PathValue("id"), req.Reason)
		reply(w, info, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/stop-retry", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.StopRetry(r.PathValue("id"))
		reply(w, info, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/retry-now", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.RetryNow(r.PathValue("id"))
		reply(w, info, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/quota-check", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.QuotaCheck(r.PathValue("id"))
		reply(w, info, err)
	})
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/move", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cwd string `json:"cwd"`
		}
		if !decode(w, r, &req) {
			return
		}
		info, err := m.MoveChat(r.PathValue("id"), req.Cwd)
		reply(w, info, err)
	})
	action("cancel", m.Cancel)
	action("stop-all", m.StopAll)
	mux.HandleFunc("POST "+Prefix+"/sessions/{id}/tasks/{task}/stop", func(w http.ResponseWriter, r *http.Request) {
		info, err := m.StopTask(r.PathValue("id"), r.PathValue("task"))
		reply(w, info, err)
	})
	action("stop", m.Stop)
	action("start", m.Start)
	action("read", func(id string) error { m.MarkRead(id); return nil })
	mux.HandleFunc("DELETE "+Prefix+"/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"status": "deleted"}, m.Delete(r.PathValue("id")))
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(PeerHeader) == "" && r.URL.Query().Get("active") == "1" {
			m.NoteHere()
		}
		mux.ServeHTTP(w, r)
	})
}

func (m *Manager) apiOverview(w http.ResponseWriter, r *http.Request) {
	host, _ := os.Hostname()
	home := envValue(m.Launcher.environ(), "HOME")
	mode, _ := m.DeviceMode()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	type acct struct {
		Provider      string `json:"provider"`
		Account       string `json:"account"`
		Name          string `json:"name"`
		Active        bool   `json:"active,omitempty"`
		Group         string `json:"group,omitempty"`
		BorrowedFrom  string `json:"borrowed_from,omitempty"`
		LentTo        string `json:"lent_to,omitempty"`
		HoldState     string `json:"hold_state,omitempty"`
		Peer          string `json:"peer,omitempty"`
		SourceAccount string `json:"source_account,omitempty"`
		SeatID        string `json:"seat_id,omitempty"`
		Assigned      bool   `json:"assigned,omitempty"`
		Empty         bool   `json:"empty,omitempty"`
	}
	var accts []acct
	fullAccts := m.accountList(ctx)
	cachedQuotas := m.CachedAccountQuotas(fullAccts)
	cachedGroup := map[string]string{}
	for _, q := range cachedQuotas {
		if q.Group != "" {
			cachedGroup[accountKey(q.Provider, q.Account)] = q.Group
		}
	}
	for _, a := range fullAccts {
		grp := a.Group
		if g := cachedGroup[accountKey(a.Provider, a.Account)]; g != "" {
			grp = g
		}
		accts = append(accts, acct{
			Provider: a.Provider, Account: a.Account, Name: a.Name, Active: a.Active, Group: grp,
			BorrowedFrom: a.BorrowedFrom, LentTo: a.LentTo, HoldState: a.HoldState,
			Peer: a.Peer, SourceAccount: a.SourceAccount, SeatID: a.SeatID, Assigned: a.Assigned,
			Empty: a.Empty,
		})
	}
	// Agents that share another agent's sign-ins (the Claude ACP adapter runs Claude Code) can
	// start on its logins too; they are listed here only, so limits and alerts are not doubled.
	avail := map[string]bool{}
	for _, ps := range m.Providers() {
		avail[ps.ID] = ps.Available
	}
	groups := m.ProfileGroups()
	for _, ps := range m.Providers() {
		fam := loginFamily(ps.ID)
		if !ps.Available || fam == ps.ID || avail[fam] {
			// With the agent itself installed, its adapter would only repeat each sign-in.
			continue
		}
		first := true
		for _, l := range m.logins(m.Settings()) {
			if l.Provider != fam {
				continue
			}
			if first {
				accts = append(accts, acct{Provider: ps.ID, Name: ps.Name, Group: InferProfileGroup(ps.ID, "", "", "", groups)})
				first = false
			}
			accts = append(accts, acct{
				Provider: ps.ID, Account: l.Name, Name: ps.Name + " · " + l.Name,
				Group: InferProfileGroup(ps.ID, "", "", "", groups),
			})
		}
	}
	sessions := m.List()
	// The Covey MCP looks its own chat up here, which may be a background chat.
	if r.URL.Query().Get("background") != "1" || r.Header.Get(PeerHeader) != "" {
		sessions = listed(sessions)
	}
	projects, projectWorkspaces := m.projectCatalog(r.Header.Get(PeerHeader) == "")
	m.wantModelLists()
	send(w, map[string]any{"host": host, "home": home, "providers": m.Providers(), "known_models": m.Known(), "last_choices": m.LastChoices(), "last_profile": m.LastProfile(), "modes": m.providerModes(), "sessions": m.labelled(mine(sessions, r.Header.Get(PeerHeader))), "recent": m.recentDirs(home),
		"mode": mode, "accounts": accts, "quotas": cachedQuotas, "workspaces": m.Workspaces(), "profile_groups": groups, "pinned_folders": m.PinnedFolders(), "cli_sessions": m.CLISessions(), "project_loans": m.projectLoansSummary(), "projects": projects, "project_workspaces": projectWorkspaces, "workspace_roots": m.WorkspaceRoots(), "project_permission_modes": m.projectPermissionModes()})
}

// recentDirs lists real project folders chats ran in, most recent first, excluding the home
// directory and temporary Quick Chat folders.
func (m *Manager) recentDirs(home string) []string {
	env := m.Launcher.environ()
	seen := map[string]bool{}
	var out []string
	for _, info := range m.List() {
		if info.Cwd == "" || info.Quick || isQuickChatDir(info.Cwd, env) || isHomeDir(info.Cwd, env) {
			continue
		}
		if home != "" && filepath.Clean(info.Cwd) == filepath.Clean(home) {
			continue
		}
		if !seen[info.Cwd] {
			seen[info.Cwd] = true
			out = append(out, info.Cwd)
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// apiDirs lists the subfolders of a folder for the folder picker.
func (m *Manager) apiDirs(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("path")
	if dir == "" {
		dir = envValue(m.Launcher.environ(), "HOME")
	}
	dir = filepath.Clean(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail(w, errors.Join(ErrBadRequest, err))
		return
	}
	hidden := r.URL.Query().Get("hidden") == "1"
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") && !hidden {
			continue
		}
		if e.IsDir() {
			names = append(names, e.Name())
		} else if e.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && st.IsDir() {
				names = append(names, e.Name())
			}
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	_, gitErr := os.Stat(filepath.Join(dir, ".git"))
	send(w, map[string]any{"path": dir, "parent": filepath.Dir(dir), "dirs": names, "git": gitErr == nil})
}

// makeChatDir creates name (one or more folders, "a/b") inside the absolute folder parent.
func makeChatDir(parent, name string) (string, error) {
	name = strings.Trim(strings.TrimSpace(name), "/")
	if !filepath.IsAbs(parent) || name == "" || len(name) > 255 {
		return "", fmt.Errorf("%w: give a folder name", ErrBadRequest)
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
			return "", fmt.Errorf("%w: %q is not a folder name", ErrBadRequest, name)
		}
	}
	dir := filepath.Join(filepath.Clean(parent), name)
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		return "", fmt.Errorf("%w: %s is a file", ErrBadRequest, dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.Join(ErrBadRequest, err)
	}
	return dir, nil
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := httputil.DecodeJSON(r, 1<<20, v); err != nil {
		fail(w, errors.Join(ErrBadRequest, err))
		return false
	}
	return true
}

// SystemStats is this device's CPU, RAM and GPU sampler, one per Manager.
func (m *Manager) SystemStats() *sysstats.Sampler {
	m.sysOnce.Do(func() { m.sys = sysstats.New(m.State) })
	return m.sys
}

func send(w http.ResponseWriter, v any) {
	w.Header().Set("Cache-Control", "no-store")
	httputil.WriteJSON(w, http.StatusOK, v)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	send(w, v)
}

func fail(w http.ResponseWriter, err error) {
	if code, status, ok := secretError(err); ok {
		httputil.WriteError(w, status, code, err.Error())
		return
	}
	code, status := "chat_failed", http.StatusBadGateway
	var ni *NotInstalledError
	switch {
	case errors.Is(err, ErrNoSession):
		code, status = "chat_gone", http.StatusNotFound
	case errors.Is(err, ErrNoProvider):
		code, status = "unknown_agent", http.StatusNotFound
	case errors.As(err, &ni):
		code, status = "agent_not_installed", http.StatusNotFound
	case errors.Is(err, ErrCustodyOnly):
		code, status = "custody_only", http.StatusForbidden
	case errors.Is(err, ErrBadRequest):
		code, status = "bad_request", http.StatusBadRequest
	case errors.Is(err, ErrBusy):
		code, status = "signin_busy", http.StatusConflict
	case errors.Is(err, ErrConflict):
		code, status = "lease_ended", http.StatusConflict
	case errors.Is(err, ErrProcessRefused):
		code, status = "process_refused", http.StatusConflict
	}
	msg := err.Error()
	msg = strings.TrimPrefix(msg, ErrBadRequest.Error()+": ")
	msg = strings.TrimPrefix(msg, ErrBadRequest.Error()+"\n")
	msg = strings.TrimPrefix(msg, ErrBusy.Error()+": ")
	msg = strings.TrimPrefix(msg, ErrConflict.Error()+": ")
	msg = strings.TrimPrefix(msg, ErrProcessRefused.Error()+": ")
	httputil.WriteError(w, status, code, msg)
}

// mine marks the chats the asking paired device started.
func mine(list []Info, peer string) []Info {
	for i := range list {
		list[i].Mine = peer != "" && list[i].Origin == peer
	}
	return list
}

// accountLabel names the sign-in chat i runs with, for agents with sign-ins (Claude Code,
// Codex, Antigravity): the Covey sign-in, or what the agent's own login is.
func (m *Manager) accountLabel(i Info) string {
	if i.Account != "" {
		if b := m.heldBorrow(i.Provider, i.Account); b != nil {
			if b.Assigned {
				return borrowLabel(b.Name)
			}
			return "Borrower · " + borrowLabel(b.Name)
		}
		return i.Account
	}
	switch loginFamily(i.Provider) {
	case "claude", "codex", "agy":
		if same := m.defaultSignin(loginFamily(i.Provider)).same; same != "" {
			return same
		}
		return "default"
	}
	return ""
}

func (m *Manager) labelled(list []Info) []Info {
	cli := m.CLISessions()
	for i := range list {
		list[i].AccountLabel = m.accountLabel(list[i])
		if c := m.cliOpen(list[i], cli); c != nil {
			list[i].InTerminal = c.ID
		}
	}
	return list
}
