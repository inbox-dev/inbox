package service

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestServicePlans(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, goos := range []string{"darwin", "linux", "windows"} {
		p, e := Build(goos, "/work/a & b", "/home/user", "/bin/inbox", 501)
		if e != nil {
			t.Fatal(e)
		}
		if len(p.Install) == 0 || len(p.Uninstall) == 0 {
			t.Fatal(p)
		}
		if goos != "linux" {
			var v interface{}
			if e = xml.Unmarshal([]byte(p.Body), &v); e != nil {
				t.Fatal(e)
			}
		}
		if strings.Contains(p.Body, "python") || !strings.Contains(p.Body, "inbox") {
			t.Fatal("legacy dependency or missing inbox command")
		}
		if goos == "darwin" {
			if !strings.Contains(p.Body, "<key>AbandonProcessGroup</key><true/>") || !strings.Contains(p.Body, "<key>ExitTimeOut</key><integer>15</integer>") {
				t.Fatalf("darwin plist missing seamless reload keys: %s", p.Body)
			}
		}
	}
	if _, e := Build("darwin", "/work\nInjected", "/home", "/bin/app", 501); e == nil {
		t.Fatal("accepted newline")
	}
}
