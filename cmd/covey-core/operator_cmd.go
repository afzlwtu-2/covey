//go:build !slim || agents || mcp

// `covey operator`: for an agent in a Covey chat, the device the owner operates the chat from, and opening a page in that device's chat browser or ringing it.
package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"covey/internal/agentchat"
)

const operatorUsage = `operator                          which device operates this chat (JSON)
operator open URL                 show URL in that device's Covey chat browser (localhost here is forwarded)
operator ring [--mode notify|ring|vibrate] [MESSAGE]
                                  alert the owner on that device (notify: its normal sound)
operator say SUMMARY              read a short summary aloud there (when Read aloud is on; else a quiet notification)`

func operatorCommand(state string, args []string, stdin io.Reader) error {
	id := os.Getenv("COVEY_CHAT_ID")
	if id == "" {
		return errors.New("covey operator runs inside a Covey agent chat (COVEY_CHAT_ID is not set)\n" + operatorUsage)
	}
	base := agentchat.Prefix + "/sessions/" + id + "/operator"
	if len(args) == 0 || args[0] == "info" {
		return chatCommand(state, []string{"chat", "get", base}, stdin)
	}
	switch args[0] {
	case "open":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New("operator open URL")
		}
		b, _ := json.Marshal(map[string]string{"url": args[1]})
		return chatCommand(state, []string{"chat", "post", base + "/open", string(b)}, stdin)
	case "ring":
		mode, rest := "notify", args[1:]
		if len(rest) >= 2 && rest[0] == "--mode" {
			mode, rest = rest[1], rest[2:]
		} else if len(rest) >= 1 && strings.HasPrefix(rest[0], "--mode=") {
			mode, rest = strings.TrimPrefix(rest[0], "--mode="), rest[1:]
		}
		b, _ := json.Marshal(map[string]string{"mode": mode, "message": strings.Join(rest, " ")})
		return chatCommand(state, []string{"chat", "post", base + "/ring", string(b)}, stdin)
	case "say":
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			return errors.New("operator say SUMMARY")
		}
		b, _ := json.Marshal(map[string]string{"mode": "speak", "message": text})
		return chatCommand(state, []string{"chat", "post", base + "/ring", string(b)}, stdin)
	case "help", "-h", "--help":
		_, err := io.WriteString(os.Stdout, operatorUsage+"\n")
		return err
	}
	return errors.New(operatorUsage)
}
