// The Server Agent role as Covey itself reads it (agentchat keeps it with the chat settings).
package main

import (
	"bytes"
	"context"
	"covey/internal/netgw/socket"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

const serverRole = "cloud" // agentchat.RoleServer

func isServerRole(role string) bool { return role == serverRole || role == "server" }

// chatSocket is the app's private socket to the agent's chats.
func chatSocket(state string) string { return filepath.Join(state, "chat.sock") }

// agentJSON calls the running agent's chat API.
func agentJSON(state, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d socket.Dialer
			return d.DialContext(ctx, "unix", chatSocket(state))
		}}}
	req, err := http.NewRequest(method, "http://covey"+path, body)
	if err != nil {
		return err
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return fmt.Errorf("the agent answered %s", res.Status)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
