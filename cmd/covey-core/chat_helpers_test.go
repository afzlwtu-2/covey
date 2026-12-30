// Tests how the terminal chat shows a stuck request with helpers at work, Stop everything, background chats and a question closed without an answer.
package main

import (
	"slices"
	"strings"
	"testing"

	"covey/internal/agentchat"
)

func menuLabels(v *chatView) []string {
	var out []string
	for _, it := range v.menu.items {
		out = append(out, strings.TrimSpace(it.label+" "+it.right))
	}
	return out
}

func pick(t *testing.T, v *chatView, label string) chatCmd {
	t.Helper()
	i := slices.IndexFunc(v.menu.items, func(it menuItem) bool { return strings.HasPrefix(it.label, label) })
	if i < 0 {
		t.Fatalf("no %q in %q", label, menuLabels(v))
	}
	return v.choose(v.menu.items[i])
}

func TestChatHelpersAndBackgroundChats(t *testing.T) {
	v := chatFixture(80, 40)
	v.items = append(v.items, agentchat.Item{ID: "q1", Kind: agentchat.KindRequest, Request: &agentchat.Request{Kind: agentchat.RequestQuestion, Title: "Use the key?", State: "dismissed"}})
	v.info.Status, v.info.AgentRetry, v.info.AgentRetryMax, v.info.AgentRetryWhy = agentchat.StatusWorking, 2, 10, "no answer from the service"
	v.info.Background = 3
	v.info.BackgroundTasks = []agentchat.BackgroundTask{{ID: "a", Kind: agentchat.TaskHelper}, {ID: "b", Kind: agentchat.TaskHelper}, {ID: "c", Kind: agentchat.TaskShell}}
	v.info.Children = &agentchat.ChildCounts{Total: 2, Waiting: 1}
	lines, _ := v.render()
	text := strings.Join(strings.Fields(screenText(lines)), " ")
	for _, want := range []string{"No answer from the service · retry 2 of 10 · 2 helpers, 1 background task still running", "2 background chats · 1 waiting for you", "Use the key? · closed without an answer"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q missing in\n%s", want, text)
		}
	}
	v.rootMenu()
	if cmd := pick(t, v, "Retry now"); cmd.op != "retry-now" || v.menu != nil {
		t.Fatalf("retry: %+v", cmd)
	}
	v.rootMenu()
	if cmd := pick(t, v, "Stop everything"); cmd.op != "" || !strings.Contains(strings.Join(menuLabels(v), "|"), "2 helpers, 1 background task, 1 background chat") {
		t.Fatalf("it must ask first and name what ends: %+v %q", cmd, menuLabels(v))
	}
	if cmd := v.choose(v.menu.items[0]); cmd.op != "" || v.menu != nil {
		t.Fatalf("the first choice keeps them: %+v", cmd)
	}
	v.rootMenu()
	pick(t, v, "Stop everything")
	if cmd := pick(t, v, "Stop the turn and"); cmd.op != "stop-all" {
		t.Fatalf("stop: %+v", cmd)
	}
	v.switchTo(agentchat.Info{ID: "child", Parent: "c1"})
	v.rootMenu()
	if cmd := pick(t, v, "Back to the chat"); cmd.op != "open-chat" || cmd.item != "c1" {
		t.Fatalf("back: %+v", cmd)
	}
	v.rootMenu()
	if got := strings.Join(menuLabels(v), "|"); strings.Contains(got, "Stop everything") || !strings.Contains(got, "Keep as a normal chat") {
		t.Fatalf("a background chat's menu: %s", got)
	}
}
