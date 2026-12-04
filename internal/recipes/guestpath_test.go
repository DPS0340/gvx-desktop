package recipes

import (
	"testing"
)

// A Windows path is shared at its drive as a folder; one that names no
// folder of a drive has no guest path.
func TestGuestPath(t *testing.T) {
	for host, want := range map[string]string{
		`C:\Users\me`:         "/c/Users/me",
		`c:\Users\me\src\`:    "/c/Users/me/src",
		`D:/work/app`:         "/d/work/app",
		`C:\`:                 "/c",
		`\\server\share\x`:    "",
		`Users\me`:            "",
		`C:`:                  "",
		`C:Users`:             "",
		`/Users/me`:           "",
		`C:\Users\me\..\you`:  "/c/Users/you",
		`E:\a b\ünïcode dir`:  "/e/a b/ünïcode dir",
		`1:\not\a\drive\here`: "",
	} {
		got, err := guestPath("windows", host)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("windows %q: %q, %v; want %q", host, got, err, want)
		}
	}
	for host, want := range map[string]string{
		"/Users/me":       "/Users/me",
		"/home/me/src/":   "/home/me/src",
		"relative/folder": "",
	} {
		got, err := guestPath("linux", host)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("linux %q: %q, %v; want %q", host, got, err, want)
		}
	}
}
