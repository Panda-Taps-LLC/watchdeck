package main

import (
	"fmt"
	"io"

	"github.com/Panda-Taps-LLC/watchdeck/internal/agentstat"
	"github.com/Panda-Taps-LLC/watchdeck/internal/paths"
)

const opencodeUsage = `usage: watchdeck opencode install|uninstall|status

Shows opencode sessions in the dashboard as working, waiting for you or done.
opencode keeps a question on screen in memory only, so this needs a small
plugin: install writes ~/.config/opencode/plugins/watchdeck.js, which records
each session's title, folder, model and state in watchdeck's state directory
on this computer. Restart opencode afterwards; its
first start with any plugin can take a minute, because opencode installs its
own plugin packages from npm once. The plugin blocks nothing:
watchdeck's rules, sandbox and budgets do not apply in opencode.
uninstall deletes the plugin and what it recorded.
Exit 0 on success, 2 when a file cannot be read or written, 3 usage.

`

func cmdOpencode(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprint(stderr, opencodeUsage)
		return 3
	}
	hp, _, err := hostPaths()
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck opencode:", err)
		return 2
	}
	dir, status := hp.OpencodeDir(), agentstat.StatusDir(hp.StateDir)
	path := agentstat.PluginPath(dir)
	var changed bool
	switch args[0] {
	case "install":
		if changed, err = agentstat.InstallPlugin(dir, status); err != nil {
			break
		}
		if !changed {
			fmt.Fprintf(stdout, "%s: already installed, nothing changed\n", path)
			return 0
		}
		fmt.Fprintf(stdout, "wrote %s\nRestart opencode. Its sessions then show in the dashboard from their next turn on.\nIts first start with any plugin can take a minute: opencode installs its own plugin packages from npm once.\nThe plugin only reports: no rule, sandbox or budget applies in opencode.\n", path)
	case "uninstall":
		if changed, err = agentstat.UninstallPlugin(dir, status); err != nil {
			break
		}
		if !changed {
			fmt.Fprintf(stdout, "%s: nothing to remove\n", path)
			return 0
		}
		fmt.Fprintf(stdout, "removed %s\nAn opencode that is running keeps the plugin until it is restarted.\n", path)
	case "status":
		installed, current, serr := agentstat.PluginState(dir, status)
		if err = serr; err != nil {
			break
		}
		word := "not installed"
		switch {
		case installed && current:
			word = "installed"
		case installed:
			word = "installed, but not this version's: run watchdeck opencode install"
		}
		fmt.Fprintf(stdout, "%s\n  plugin:  %s\n", path, word)
	default:
		fmt.Fprint(stderr, opencodeUsage)
		return 3
	}
	if err != nil {
		fmt.Fprintln(stderr, "watchdeck opencode:", err)
		return 2
	}
	return 0
}

// planOpencode adds the step that deletes the opencode plugin.
func planOpencode(p *uninstallPlan, hp paths.Paths) {
	dir, status := hp.OpencodeDir(), agentstat.StatusDir(hp.StateDir)
	path := displayHome(agentstat.PluginPath(dir), hp.Home)
	installed, _, err := agentstat.PluginState(dir, status)
	if err != nil {
		p.note("left %s alone: %v", path, err)
		return
	}
	if !installed {
		return
	}
	p.add(uninstallStep{
		label: "delete " + path,
		what:  "the opencode plugin",
		apply: func() (string, error) {
			if _, err := agentstat.UninstallPlugin(dir, status); err != nil {
				return "", err
			}
			return "deleted " + path, nil
		},
	})
}
