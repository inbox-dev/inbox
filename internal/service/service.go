// Package service installs the current executable using each OS's per-user service manager.
package service

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/workspace"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Command struct {
	Name string   `json:"command"`
	Args []string `json:"args"`
}
type Plan struct {
	Path      string    `json:"path"`
	Body      string    `json:"content"`
	Install   []Command `json:"install"`
	Uninstall []Command `json:"uninstall"`
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(s) + `"`
}
func windowsQuoteArg(s string) string {
	escaped := strings.ReplaceAll(s, `"`, `\"`)
	if strings.HasSuffix(escaped, `\`) {
		escaped += `\`
	}
	return `"` + escaped + `"`
}
func Build(goos, root, home, exe string, uid int) (Plan, error) {
	for _, value := range []string{root, home, exe} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return Plan{}, fmt.Errorf("invalid service path")
		}
	}
	args := []string{exe, "--workspace", root, "run"}
	switch goos {
	case "darwin":
		body := `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>local.inbox</string><key>ProgramArguments</key><array>`
		for _, a := range args {
			body += "<string>" + xmlEscape(a) + "</string>"
		}
		body += `</array><key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>AbandonProcessGroup</key><true/><key>ExitTimeOut</key><integer>15</integer><key>StandardOutPath</key><string>` + xmlEscape(filepath.Join(workspace.New(root).State(), "service.log")) + `</string><key>StandardErrorPath</key><string>` + xmlEscape(filepath.Join(workspace.New(root).State(), "service.err")) + `</string><key>EnvironmentVariables</key><dict><key>PATH</key><string>` + xmlEscape(os.Getenv("PATH")) + `</string></dict></dict></plist>`
		path := filepath.Join(home, "Library", "LaunchAgents", "local.inbox.plist")
		domain := "gui/" + strconv.Itoa(uid)
		return Plan{path, body, []Command{{"launchctl", []string{"bootstrap", domain, path}}}, []Command{{"launchctl", []string{"bootout", domain, path}}}}, nil
	case "linux":
		quoted := []string{}
		for _, a := range args {
			quoted = append(quoted, systemdQuote(a))
		}
		body := "[Unit]\nDescription=Inbox file-driven agent workspace\n[Service]\nExecStart=" + strings.Join(quoted, " ") + "\nRestart=on-failure\nEnvironment=" + systemdQuote("PATH="+os.Getenv("PATH")) + "\n[Install]\nWantedBy=default.target\n"
		path := filepath.Join(home, ".config", "systemd", "user", "inbox.service")
		return Plan{path, body, []Command{{"systemctl", []string{"--user", "daemon-reload"}}, {"systemctl", []string{"--user", "enable", "--now", "inbox.service"}}}, []Command{{"systemctl", []string{"--user", "disable", "--now", "inbox.service"}}}}, nil
	case "windows":
		// Task Scheduler uses an XML command and individual argument string, avoiding cmd.exe parsing.
		argString := `--workspace ` + windowsQuoteArg(root) + ` run`
		body := `<?xml version="1.0" encoding="UTF-8"?><Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><Triggers><LogonTrigger><Enabled>true</Enabled></LogonTrigger></Triggers><Principals><Principal id="Author"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals><Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><StartWhenAvailable>true</StartWhenAvailable><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure></Settings><Actions Context="Author"><Exec><Command>` + xmlEscape(exe) + `</Command><Arguments>` + xmlEscape(argString) + `</Arguments><WorkingDirectory>` + xmlEscape(root) + `</WorkingDirectory></Exec></Actions></Task>`
		path := filepath.Join(workspace.New(root).State(), "inbox-task.xml")
		return Plan{path, body, []Command{{"schtasks", []string{"/Create", "/TN", "Inbox", "/XML", path}}, {"schtasks", []string{"/Run", "/TN", "Inbox"}}}, []Command{{"schtasks", []string{"/Delete", "/TN", "Inbox", "/F"}}}}, nil
	default:
		return Plan{}, fmt.Errorf("unsupported OS: %s", goos)
	}
}
func Current(p workspace.Paths) (Plan, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Plan{}, err
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	stable := filepath.Join(p.State(), "bin", "inbox"+ext)
	return Build(runtime.GOOS, p.Root, home, stable, os.Getuid())
}
func Execute(p workspace.Paths, install bool) error {
	plan, err := Current(p)
	if err != nil {
		return err
	}
	if install {
		if _, err := os.Lstat(plan.Path); err == nil {
			return fmt.Errorf("service already configured; run service uninstall before reinstalling")
		} else if !os.IsNotExist(err) {
			return err
		}
		if runtime.GOOS == "windows" && exec.Command("schtasks", "/Query", "/TN", "Inbox").Run() == nil {
			return fmt.Errorf("inbox is already registered; uninstall its original workspace service first")
		}
		if err = p.Ensure(); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			return err
		}
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		if err = workspace.AtomicWrite(filepath.Join(p.State(), "bin", "inbox"+ext), data, 0700); err != nil {
			return err
		}
		if err = workspace.AtomicWrite(plan.Path, []byte(plan.Body), 0600); err != nil {
			return err
		}
	}
	if !install {
		definition, err := os.ReadFile(plan.Path)
		if err != nil {
			return fmt.Errorf("service definition: %w", err)
		}
		expected := "<string>" + xmlEscape(p.Root) + "</string>"
		switch runtime.GOOS {
		case "windows":
			expected = "<WorkingDirectory>" + xmlEscape(p.Root) + "</WorkingDirectory>"
		case "linux":
			expected = systemdQuote("--workspace") + " " + systemdQuote(p.Root) + " "
		}
		if !bytes.Contains(definition, []byte(expected)) {
			return fmt.Errorf("service belongs to another workspace")
		}
		stop := filepath.Join(p.State(), "service-stop")
		if err := workspace.AtomicWrite(stop, []byte("stop\n"), 0600); err != nil {
			return err
		}
		deadline := time.Now().Add(20 * time.Second)
		var guard *lock.Lock
		for {
			guard, err = lock.Acquire(filepath.Join(p.State(), "watcher.lock"))
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("watcher did not finish shutdown; service left installed: %w", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		defer func() { _ = guard.Close() }()
	}
	commands := plan.Uninstall
	if install {
		commands = plan.Install
	}
	for _, c := range commands {
		cmd := exec.Command(c.Name, c.Args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			if install {
				_ = os.Remove(plan.Path)
			}
			return fmt.Errorf("%s: %w: %s", c.Name, err, strings.TrimSpace(string(out)))
		}
	}
	if !install {
		if err = os.Remove(plan.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err = os.Remove(filepath.Join(p.State(), "service-stop")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
