// Hands signed offline packages installed here to paired devices, which check the signature themselves.
package server

import (
	"covey/internal/addonpack"
	"covey/protocol"
	"io"
	"net/http"
	"sort"
	"strconv"
)

func (s *Server) offeredPackages() []protocol.AddonPackage {
	out := []protocol.AddonPackage{}
	if s.StateDir == "" || addonpack.Publisher == "" {
		return out
	}
	entries, err := addonpack.Store{State: s.StateDir}.List()
	if err != nil {
		return out
	}
	for _, e := range entries {
		out = append(out, protocol.AddonPackage{ID: e.ID, Version: e.Version, Bytes: int64(e.Bytes)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *Server) addonPackages(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	send(w, 200, protocol.AddonPackages{Packages: s.offeredPackages()})
}

func (s *Server) addonPackage(w http.ResponseWriter, r *http.Request) {
	if !s.paired(r) {
		fail(w, 403, "unpaired_device")
		return
	}
	if s.StateDir == "" || addonpack.Publisher == "" {
		fail(w, 404, "no_package")
		return
	}
	f, err := addonpack.Store{State: s.StateDir}.Pack(r.PathValue("id"))
	if err != nil {
		fail(w, 404, "no_package")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fail(w, 404, "no_package")
		return
	}
	h := w.Header()
	h.Set("X-Covey-Version", "1")
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(200)
	_, _ = io.Copy(w, f)
}
