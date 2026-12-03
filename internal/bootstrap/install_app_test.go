package bootstrap

import "testing"

func TestInstallAppReportsWhatItCannotDoWithoutTouchingTheTarget(t *testing.T) {
	none := func(string) string { return "" }
	run := func(string, string) (string, string, error) {
		t.Fatal("nothing may run on the target")
		return "", "", nil
	}
	var res Result
	installApp(nil, Request{InstallApp: true}, "linux-aarch64", "/s", "/s/bin/covey-core", none, nil, run, &res)
	if res.AppInstalled || res.AppError == "" {
		t.Fatalf("an arm64 target has no bundled app: %+v", res)
	}
	res = Result{}
	installApp(nil, Request{InstallApp: true}, "linux-x86_64", "/s", "/s/bin/covey-core", none, nil, run, &res)
	if res.AppInstalled || res.AppError == "" {
		t.Fatalf("a missing bundle must be reported: %+v", res)
	}
}
