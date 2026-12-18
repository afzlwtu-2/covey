// Tests that chat list rows stay small: a list read carries no slash commands, models or modes, while the open chat's events still do.
package agentchat

import (
	"context"
	"testing"
)

func TestListRowsLeaveOutSlashCommands(t *testing.T) {
	m, s, _, _ := queueTestChat(t)
	s.update(func(i *Info) { i.Commands = []Command{{Name: "compact"}, {Name: "review", Hint: "[pr]"}} })
	for _, row := range m.List() {
		if row.ID == s.Info().ID && (row.Commands != nil || row.Models != nil || row.Modes != nil) {
			t.Fatalf("list row carries %d commands", len(row.Commands))
		}
	}
	if ev := s.Events(context.Background(), 0, 0); ev.Info == nil || len(ev.Info.Commands) != 2 {
		t.Fatalf("the open chat lost its commands: %+v", ev.Info)
	}
}

func TestEventsSendSlashCommandsOnlyWhenTheyChange(t *testing.T) {
	_, s, _, _ := queueTestChat(t)
	s.update(func(i *Info) { i.Commands = []Command{{Name: "compact"}} })
	seen := s.Info().Seq
	s.update(func(i *Info) { i.Title = "renamed" })
	if ev := s.Events(context.Background(), seen, 0); ev.Info == nil || ev.Info.Commands != nil {
		t.Fatalf("unchanged commands sent again: %+v", ev.Info)
	}
	seen = s.Info().Seq
	s.update(func(i *Info) { i.Commands = append(i.Commands, Command{Name: "review"}) })
	if ev := s.Events(context.Background(), seen, 0); ev.Info == nil || len(ev.Info.Commands) != 2 {
		t.Fatalf("changed commands not sent: %+v", ev.Info)
	}
	if ev := s.Events(context.Background(), seen-1, 0); ev.Info == nil || len(ev.Info.Commands) != 2 {
		t.Fatalf("a client behind the change missed it: %+v", ev.Info)
	}
}
