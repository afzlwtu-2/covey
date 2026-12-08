package bootstrap

import (
	"slices"
	"testing"

	"covey/internal/sshserver"
)

func TestTmuxDirectoriesFollowTheRequestedClient(t *testing.T) {
	out := "C%1\t/dev/pts/2\nC%2\t/dev/pts/3\n" +
		"P%1\t/work/first\nP%2\t/work/with\\ space\\\nnext\n" +
		"P%2\t/work/with\\ space\\\nnext\nP%3\t/work/another\n"
	got := sshserver.ParseWorkspacePaths(out, "/dev/pts/3")
	if got.Current != "/work/with space\nnext" ||
		!slices.Equal(got.Paths, []string{"/work/first", "/work/with space\nnext", "/work/another"}) {
		t.Fatalf("unexpected directories: %+v", got)
	}
	if got := sshserver.ParseWorkspacePaths(out, "/dev/pts/4"); got.Current != "" || len(got.Paths) != 3 {
		t.Fatalf("unknown client selected a directory: %+v", got)
	}
}
