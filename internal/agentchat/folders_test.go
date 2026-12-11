// Tests for the new-chat folder search: zoxide-style word matching and ranking by use, then by how closely the folder's name matches.
package agentchat

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFolderMatchLikeZoxide(t *testing.T) {
	for _, c := range []struct {
		path  string
		q     []string
		match bool
	}{
		{"/home/u/@Projects/mine/covey", []string{"covey"}, true},
		{"/home/u/@Projects/mine/covey", []string{"cov"}, true},
		{"/home/u/@Projects/mine/covey", []string{"mine", "cov"}, true},
		{"/home/u/@Projects/mine/covey/app", []string{"covey"}, false}, // the last word names the folder
		{"/home/u/@Projects/mine/covey", []string{"cov", "mine"}, false},
		{"/home/u/@Projects/mine/Covey", []string{"covey"}, true},
	} {
		if got := folderMatch(c.path, c.q); got != c.match {
			t.Errorf("%s %v: %v", c.path, c.q, got)
		}
	}
}

func TestFindFoldersRanksUseThenName(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"work/covey-old", "work/covey", "work/covey/app", "other/apps/covey", ".hidden/covey", "node_modules/covey"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Mkdir(filepath.Join(home, "work/covey/.git"), 0o700)
	m := &Manager{Launcher: &Launcher{Env: func() []string { return []string{"HOME=" + home, "PATH=/nonexistent"} }},
		sessions: map[string]*Session{}}
	// A chat used "other/apps/covey" today: it comes first.
	used := filepath.Join(home, "other/apps/covey")
	m.sessions["a"] = &Session{info: Info{ID: "a", Cwd: used, Updated: time.Now().UnixMilli()}}
	got := m.FindFolders(context.Background(), "covey", 10)
	var paths []string
	for _, h := range got {
		paths = append(paths, h.Path)
	}
	want := []string{used, filepath.Join(home, "work/covey"), filepath.Join(home, "work/covey-old")}
	if len(paths) != len(want) {
		t.Fatalf("got %v", paths)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("got %v, want %v", paths, want)
		}
	}
	if got[0].Source != "chats" || !got[1].Git || got[1].Source != "home" {
		t.Fatalf("hits %+v", got)
	}
	// No words: only used folders, not the whole home.
	if all := m.FindFolders(context.Background(), "", 10); len(all) != 1 || all[0].Path != used {
		t.Fatalf("empty query %+v", all)
	}
}
