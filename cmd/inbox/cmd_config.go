package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func configuration(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	var values map[string]any
	if err = json.Unmarshal(raw, &values); err != nil {
		return err
	}
	if len(args) == 0 {
		scanner := bufio.NewScanner(in)
		key, err := ask(scanner, out, localized(p, "Setting path (language, engines.codex.model, ...)", "配置项（language、engines.codex.model 等）"), "language")
		if err != nil {
			return err
		}
		value, err := ask(scanner, out, localized(p, "Value (JSON or text)", "新值（JSON 或文字）"), "")
		if err != nil {
			return err
		}
		return setConfig(p, cfg, values, key, value, out)
	}
	switch args[0] {
	case "show":
		if len(args) > 2 || len(args) == 2 && args[1] != "--effective" {
			return errors.New("config show [--effective]")
		}
		source := "defaults"
		if _, err = os.Stat(p.Config()); err == nil {
			source = p.Config()
		}
		if len(args) == 2 {
			return printJSON(out, map[string]any{"source": source, "values": values, "precedence": []string{"defaults", "settings/config.json", "task override (existing session binding preserved)"}})
		}
		return printJSON(out, values)
	case "get":
		if len(args) != 2 {
			return errors.New("config get KEY")
		}
		v, err := lookup(values, args[1])
		if err != nil {
			return err
		}
		return printJSON(out, v)
	case "set":
		if len(args) != 3 {
			return errors.New("config set KEY VALUE")
		}
		return setConfig(p, cfg, values, args[1], args[2], out)
	case "check":
		if err = settings.Validate(cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Configuration valid", "配置有效"))
		return nil
	case "edit":
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			fmt.Fprintln(out, workspace.FileLink(p.Config()))
			return nil
		}
		if strings.ContainsAny(editor, "\r\n") {
			return errors.New("invalid editor")
		}
		cmd := exec.Command(editor, p.Config())
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return errors.New("config get|set|show|check|edit")
	}
}

func lookup(values map[string]any, key string) (any, error) {
	parts := strings.Split(key, ".")
	var cur any = values
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("not an object: %s", key)
		}
		cur, ok = m[part]
		if !ok {
			return nil, fmt.Errorf("unknown setting: %s", key)
		}
	}
	return cur, nil
}

func setConfig(p workspace.Paths, old settings.Config, values map[string]any, key, raw string, out io.Writer) error {
	if key == "plugins.knowledge.enabled" || key == "plugins.knowledge.maintenance" ||
		key == "plugins.dreaming.enabled" || key == "plugins.dreaming.maintenance" {
		reg := plugins.DefaultRegistry()
		cur := reg.ConfigFor(old, plugins.Dreaming)
		enabled, maintenance := cur.Enabled, cur.Maintenance
		var value bool
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return errors.New(localized(p, "Expected true or false", "请输入 true 或 false"))
		}
		if strings.HasSuffix(key, ".enabled") {
			enabled = value
			if !enabled {
				maintenance = false
			}
		} else {
			maintenance = value
		}
		if err := plugins.SetDreaming(p, enabled, maintenance); err != nil {
			return err
		}
		return configSaved(p, key, out)
	}
	parts := strings.Split(key, ".")
	cur := values
	for _, part := range parts[:len(parts)-1] {
		if part == "" {
			return errors.New("empty setting path")
		}
		if cur[part] == nil {
			cur[part] = map[string]any{}
		}
		next, ok := cur[part].(map[string]any)
		if !ok {
			return fmt.Errorf("not an object: %s", part)
		}
		cur = next
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		value = raw
	}
	cur[parts[len(parts)-1]] = value
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	var cfg settings.Config
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		return err
	}
	if err = settings.Validate(cfg); err != nil {
		return err
	}
	before, after := old.Plugins[plugins.Knowledge], cfg.Plugins[plugins.Knowledge]
	if before != after {
		if err := plugins.SetKnowledge(p, after.Enabled, after.Maintenance); err != nil {
			return err
		}
		return configSaved(p, key, out)
	}
	if old.Language != cfg.Language {
		if err = templates.CheckLanguageChange(p); err != nil {
			return err
		}
	}
	if err = settings.Save(p, cfg); err != nil {
		return err
	}
	if old.Language != cfg.Language {
		if err = templates.Language(p, cfg.Language); err != nil {
			if restoreErr := settings.Save(p, old); restoreErr != nil {
				return fmt.Errorf("language template: %v; restore settings: %w", err, restoreErr)
			}
			return err
		}
	}
	return configSaved(p, key, out)
}

func watcherStatus(p workspace.Paths) (string, error) {
	guard, err := lock.Acquire(filepath.Join(p.Root, ".state", "watcher.lock"))
	if err == nil {
		guard.Close()
		return "stopped", nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.Errno(33)) {
		return "running", nil
	}
	return "", err
}

func configSaved(p workspace.Paths, key string, out io.Writer) error {
	fmt.Fprintf(out, localized(p, "Saved: %s\n%s\n", "已保存：%s\n%s\n"), key, settings.ChangeMessage(language(p), key))
	status, err := watcherStatus(p)
	if err != nil {
		return err
	}
	if status == "running" {
		fmt.Fprintln(out, localized(p, "Watcher running; it will validate this change on its next scan. See inbox status for acknowledgement.", "监视进程正在运行，下次扫描会校验这次改动；可用 inbox status 查看读取结果。"))
	} else {
		fmt.Fprintln(out, localized(p, "Watcher stopped; this takes effect after it starts.", "监视进程未运行，启动后才会采用这次改动。"))
	}
	return nil
}
