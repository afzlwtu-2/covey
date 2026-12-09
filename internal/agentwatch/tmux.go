// Reads agent panes through tmux (live panes, the visible screen, numbered choices) and types answers into them.
package agentwatch

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode"

	"covey/internal/alerts"
)

// tmuxBin is the tmux program; tests point it at a fake.
var tmuxBin = "tmux"

func tmux(socket string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if socket != "" {
		args = append([]string{"-S", socket}, args...)
	}
	return exec.CommandContext(ctx, tmuxBin, args...).Output()
}

// SocketFromEnv returns the server socket in a $TMUX value ("/tmp/tmux-1000/default,123,0").
func SocketFromEnv(v string) string {
	if i := strings.IndexByte(v, ','); i >= 0 {
		return v[:i]
	}
	return v
}

// livePanes lists the pane IDs on one tmux server; an error means the server is gone.
func livePanes(socket string) (map[string]bool, error) {
	out, err := tmux(socket, "list-panes", "-a", "-F", "#{pane_id}")
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, id := range strings.Fields(string(out)) {
		live[id] = true
	}
	return live, nil
}

// screenLines is how much of the bottom of a pane a waiting agent's screen keeps.
const screenLines = 18

// Capture returns the bottom of a pane's visible screen without trailing blank lines.
func Capture(socket, pane string) string {
	if pane == "" {
		return ""
	}
	out, err := tmux(socket, "capture-pane", "-p", "-J", "-t", pane)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > screenLines {
		lines = lines[len(lines)-screenLines:]
	}
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, unicode.IsSpace)
	}
	return alerts.Clip(strings.Join(lines, "\n"), 2000, true)
}

// A choice line: an optional box border and cursor, then "N. label" or "N) label".
var optionLine = regexp.MustCompile(`^[\s│┃|]*(?:[❯›>▶➜→*]\s*)?([1-9])[.)]\s+(.+?)[\s│┃|]*$`)

// ParseOptions finds the last numbered list on a screen (1, 2, 3 … in order) and the line that
// asks the question above it.
func ParseOptions(screen string) (string, []alerts.Option) {
	lines := strings.Split(screen, "\n")
	for end := len(lines) - 1; end >= 0; end-- {
		m := optionLine.FindStringSubmatch(lines[end])
		if m == nil {
			continue
		}
		// Walk up to option 1 through consecutive numbered lines (wrapped labels are skipped).
		var found []alerts.Option
		want := m[1][0]
		start := -1
		for i := end; i >= 0 && i > end-3*alerts.MaxOptions; i-- {
			om := optionLine.FindStringSubmatch(lines[i])
			if om == nil {
				continue
			}
			if om[1][0] != want {
				break
			}
			found = append([]alerts.Option{{Key: om[1], Label: alerts.Clip(om[2], 80, false)}}, found...)
			if want == '1' {
				start = i
				break
			}
			want--
		}
		if start < 0 || len(found) < 2 {
			continue
		}
		prompt := ""
		for i := start - 1; i >= 0 && i >= start-3; i-- {
			if t := strings.Trim(lines[i], " │┃|╭╮╰╯─"); t != "" {
				prompt = alerts.Clip(t, 200, false)
				break
			}
		}
		return prompt, found
	}
	return "", nil
}

// Keys an answer may press besides text and a numbered choice.
var answerKeys = map[string]string{
	"enter": "Enter", "escape": "Escape", "up": "Up", "down": "Down", "tab": "Tab", "btab": "BTab",
}

// ErrAnswer is an answer with nothing to send or something that cannot be sent.
var ErrAnswer = errors.New("an answer is one choice 1-9, one line of text or one of enter, escape, up, down, tab, btab")

// sendKeys types an answer into a pane: a choice number, literal text then Enter, or one key.
func sendKeys(socket, pane string, a Answer) error {
	switch {
	case a.Option != "":
		if len(a.Option) != 1 || a.Option[0] < '1' || a.Option[0] > '9' {
			return ErrAnswer
		}
		_, err := tmux(socket, "send-keys", "-t", pane, "-l", "--", a.Option)
		return err
	case a.Text != "":
		text := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, a.Text)), " ")
		if text == "" || len(text) > 4000 {
			return ErrAnswer
		}
		if _, err := tmux(socket, "send-keys", "-t", pane, "-l", "--", text); err != nil {
			return err
		}
		// Let the program take the pasted text before the Enter that submits it.
		time.Sleep(80 * time.Millisecond)
		_, err := tmux(socket, "send-keys", "-t", pane, "Enter")
		return err
	case a.Key != "":
		key, ok := answerKeys[strings.ToLower(a.Key)]
		if !ok {
			return ErrAnswer
		}
		_, err := tmux(socket, "send-keys", "-t", pane, key)
		return err
	}
	return ErrAnswer
}
