package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func pluginCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		return printJSON(out, plugins.Entries(cfg))
	}
	switch args[0] {
	case "enable", "disable":
		if len(args) != 2 || args[1] != plugins.Knowledge {
			return errors.New("plugin enable|disable knowledge")
		}
		enabled := args[0] == "enable"
		if err := plugins.SetKnowledge(p, enabled, enabled && cfg.Plugins[plugins.Knowledge].Maintenance); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Knowledge setting saved", "知识插件设置已保存"))
		return nil
	case "maintenance":
		if len(args) != 2 || args[1] != "on" && args[1] != "off" {
			return errors.New("plugin maintenance on|off")
		}
		if err := plugins.SetKnowledge(p, true, args[1] == "on"); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Maintenance setting saved", "自动整理设置已保存"))
		return nil
	case "recall", "update":
		if args[0] == "update" && len(args) != 1 {
			return errors.New("plugin update")
		}
		query := strings.Join(args[1:], " ")
		if args[0] == "recall" && query == "" {
			data, err := io.ReadAll(io.LimitReader(in, 8<<20))
			if err != nil {
				return err
			}
			query = strings.TrimSpace(string(data))
		}
		title, body, err := plugins.Request(p, cfg, args[0], query)
		if err != nil {
			return err
		}
		id := workspace.NewID(title) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		return submit(p, []string{"--plugin", plugins.Knowledge, "--id", id, body}, strings.NewReader(""), out)
	default:
		return errors.New("plugin list|enable|disable|recall|update|maintenance")
	}
}
