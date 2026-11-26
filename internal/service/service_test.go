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
		if goos == "linux" {
			if !strings.Contains(p.Body, `Environment="PATH=/usr/bin:/bin"`) {
				t.Fatalf("linux systemd unit has invalid Environment quoting: %s", p.Body)
			}
		}
		if goos == "windows" {
			if !strings.Contains(p.Body, `encoding="UTF-8"`) {
				t.Fatalf("windows task xml missing UTF-8 declaration: %s", p.Body)
			}
		}
	}
	winPlan, err := Build("windows", `C:\Users\Alice\inbox\`, `C:\Users\Alice`, `C:\Users\Alice\inbox.exe`, -1)
	if err != nil || !strings.Contains(winPlan.Body, `--workspace &#34;C:\Users\Alice\inbox\\&#34; run`) {
		t.Fatalf("windows trailing backslash quoting mismatch: err=%v body=%s", err, winPlan.Body)
	}
	if _, e := Build("darwin", "/work\nInjected", "/home", "/bin/app", 501); e == nil {
		t.Fatal("accepted newline")
	}
}
