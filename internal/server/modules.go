// Apply live per-device service policy to matched routes, including older peers that skip discovery.
package server

import (
	"context"
	"covey/internal/actions"
	"covey/internal/agentwatch"
	"covey/internal/alerts"
	"covey/internal/devmode"
	"covey/internal/ring"
	"covey/internal/transfer"
	"covey/protocol"
	"net/http"
	"strings"
)

func routeModule(pattern string) string {
	_, p, ok := strings.Cut(pattern, " ")
	if !ok {
		p = pattern
	}
	switch p {
	case fileShareEndpoint, folderShareEndpoint:
		return "files.receive"
	case "/v1/share/text":
		return "share.receive"
	case "/v1/sync/control":
		return "sync"
	case "/v1/monitor":
		return "monitor.host"
	case "/v1/ssh":
		return "terminal"
	case desktopEndpoint:
		return "desktop"
	case devmode.Path:
		return "developer"
	case ring.Path, "/v1/actions/request", "/v1/actions/presets":
		return "actions"
	case agentwatch.ListPath, agentwatch.SubscriptionPath, agentwatch.AnswerPath, chatPrefix, chatPrefix + "/":
		return "agents.host"
	case alerts.Path, "/v1/operate", "/v1/operate/tunnel", "/v1/operate/expose":
		// The device showing another one's chats receives these; it need not run agents itself.
		return "agents"
	}
	if strings.HasPrefix(p, "/v1/files/") || strings.HasPrefix(p, "/v1/termux-files/") {
		return "files.host"
	}
	return ""
}

func featureModule(id string) string {
	switch id {
	case "remote-files-v1", protocol.TermuxFilesFeature, protocol.TerminalFilesFeature:
		return "files.host"
	case "quick-share-file-v1", transfer.SharedFolderFeature:
		return "files.receive"
	case protocol.SyncControlFeature:
		return "sync"
	case protocol.TextShareFeature:
		return "share.receive"
	case actions.Feature:
		return "actions"
	}
	return ""
}

// watchModule ends a long request when its service is turned off, even on a kept connection.
func (s *Server) watchModule(r *http.Request, id string) (*http.Request, context.CancelFunc) {
	ctx, cancel := context.WithCancel(r.Context())
	go func() {
		for {
			changed := s.Store.ModulesChanged()
			if !s.Store.ModuleEnabled(id) {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
		}
	}()
	return r.WithContext(ctx), cancel
}
