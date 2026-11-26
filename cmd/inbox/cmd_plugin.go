package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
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
		entries, err := plugins.EntriesInWorkspace(p, cfg)
		if err != nil {
			return err
		}
		return printJSON(out, entries)
	}
	switch args[0] {
	case "enable", "disable":
		if len(args) != 2 {
			return errors.New("plugin enable|disable <id>")
		}
		reg, err := plugins.WorkspaceRegistry(p)
		if err != nil {
			return err
		}
		id := reg.Resolve(args[1])
		enabled := args[0] == "enable"
		current := reg.ConfigFor(cfg, id)
		if err := reg.Set(p, id, settings.PluginConfig{Enabled: enabled, Maintenance: enabled && current.Maintenance}); err != nil {
			return err
		}
		fmt.Fprintln(out, i18n.T(cfg.Language, "cli.plugin.saved"))
		return nil
	case "maintenance":
		if len(args) < 2 || len(args) > 3 || (args[1] != "on" && args[1] != "off") {
			return errors.New("plugin maintenance on|off [id]")
		}
		id := plugins.Dreaming
		if len(args) == 3 {
			id = args[2]
		}
		if err := plugins.Set(p, id, settings.PluginConfig{Enabled: true, Maintenance: args[1] == "on"}); err != nil {
			return err
		}
		fmt.Fprintln(out, i18n.T(cfg.Language, "cli.plugin.maintenance_saved"))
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
		return submit(p, []string{"--plugin", plugins.Dreaming, "--id", id, body}, strings.NewReader(""), out)
	default:
		// Dispatch deterministic plugin tools: `inbox plugin <id> <tool> [args...]`
		reg, err := plugins.WorkspaceRegistry(p)
		if err != nil {
			return err
		}
		if _, ok := reg.Get(args[0]); ok {
			return reg.RunTool(p, cfg, args[0], args[1:], out)
		}
		return errors.New("plugin list|enable|disable|maintenance|recall|update|<id> <tool>")
	}
}
