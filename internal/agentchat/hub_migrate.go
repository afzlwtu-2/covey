// The Agent Hub migration API: scan, move into ~/.afzl-covey, undo, and the agents' rules link check and repair (this device only).
package agentchat

import (
	"net/http"
	"sync"
	"time"

	"covey/internal/hubmigrate"
)

// HubMigration is the hub's migration state for the Hub screen: whether the rules live in
// the hub, which agents read them, and which migrations can still be undone.
type HubMigration struct {
	Migrated  bool                  `json:"migrated"`
	Hub       string                `json:"hub"`
	OldPaths  []string              `json:"old_paths,omitempty"`
	Links     []hubmigrate.Link     `json:"links"`
	Rollbacks []hubmigrate.Rollback `json:"rollbacks,omitempty"`
}

var hubCleanupMu sync.Mutex
var hubCleanupAt time.Time

func (m *Manager) migrateOptions() hubmigrate.Options {
	return hubmigrate.Options{Home: m.hubPlaces().home}
}

// hubMigration is the cheap part of a scan (no file hashing), for GET /hub; it also ends
// rollbacks older than seven days, at most once an hour.
func (m *Manager) hubMigration() HubMigration {
	o := m.migrateOptions()
	hubCleanupMu.Lock()
	if time.Since(hubCleanupAt) > time.Hour {
		hubCleanupAt = time.Now()
		_, _ = hubmigrate.Cleanup(o)
	}
	hubCleanupMu.Unlock()
	st := hubmigrate.Status(o)
	return HubMigration{Migrated: st.Migrated, Hub: st.Hub, OldPaths: st.OldPaths, Links: st.Links, Rollbacks: st.Rollbacks}
}

func (m *Manager) migrateRoutes(mux *http.ServeMux) {
	local := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get(PeerHeader) != "" {
			fail(w, errLocalOnly)
			return false
		}
		return true
	}
	// GET: what a migration moves (each file checked with XXH64) and every link's state.
	mux.HandleFunc("GET "+Prefix+"/hub/migrate", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		s, err := hubmigrate.ScanHome(m.migrateOptions())
		reply(w, s, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/migrate", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		s, id, err := hubmigrate.Apply(m.migrateOptions())
		reply(w, map[string]any{"scan": s, "rollback": id}, err)
	})
	mux.HandleFunc("POST "+Prefix+"/hub/migrate/undo", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &req) || !local(w, r) {
			return
		}
		reply(w, map[string]string{"status": "undone"}, hubmigrate.Undo(m.migrateOptions(), req.ID))
	})
	mux.HandleFunc("POST "+Prefix+"/hub/links/repair", func(w http.ResponseWriter, r *http.Request) {
		if !local(w, r) {
			return
		}
		links, err := hubmigrate.RepairLinks(m.migrateOptions())
		reply(w, map[string]any{"links": links}, err)
	})
}
