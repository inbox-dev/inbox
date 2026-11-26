package runner

import (
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"strings"
)

func (s *Service) buildPrompt(task string, request []byte, answer string, resume, nativeProtocol bool, cfg settings.Config) string {
	lang := cfg.Language
	taskGoal := func() string {
		if meta, err := workspace.ReadMeta(task); err == nil && strings.TrimSpace(meta.Goal) != "" {
			return strings.TrimSpace(meta.Goal)
		}
		fields, _ := workspace.ReadDocument(string(request))
		return strings.TrimSpace(fields["goal"])
	}
	// Peer messages ALWAYS carry an explicit untrusted-provenance boundary so
	// claims inside another task session can never masquerade as user approval.
	if answer != "" && strings.HasPrefix(answer, peerMessagePrefix) {
		if end := strings.Index(answer, peerMessageEnd); end >= 0 {
			message := answer[len(peerMessagePrefix):end]
			following := strings.TrimSpace(answer[end+len(peerMessageEnd):])
			peerPrompt := ""
			if !resume && !nativeProtocol {
				namingProject := false
				if meta, err := workspace.ReadMeta(task); err == nil && meta.Naming != nil && meta.Naming.Project {
					namingProject = true
				}
				peerPrompt = staticInboxProtocol(s.paths, cfg) + "\n" + taskBindingBlock(s.paths.Root, task, taskGoal(), namingProject, lang) + "\n\n"
			}
			peerPrompt += i18n.T(lang, "runner.peer.untrusted_notice") + message + "\n"
			if following != "" {
				peerPrompt += i18n.T(lang, "runner.peer.user_reply_prefix") + following + "\n"
			}
			return peerPrompt
		}
	}

	// Native protocol engines (agy via AGENTS.md + SessionStart/Stop hooks,
	// codex via Turn-1 developer_instructions) receive pure user text with zero
	// boilerplate pollution. Resume turns on ANY engine never repeat the protocol.
	if nativeProtocol || resume {
		if answer != "" {
			return strings.TrimSpace(answer) + "\n"
		}
		return cleanRequestForPrompt(request) + "\n"
	}

	// Fallback for engines without a separate system/developer channel on Turn 1:
	// place the static protocol FIRST for maximum cross-task prefix caching,
	// followed by the compact task binding and the clean user request.
	namingProject := false
	if meta, err := workspace.ReadMeta(task); err == nil && meta.Naming != nil && meta.Naming.Project {
		namingProject = true
	}
	var b strings.Builder
	b.WriteString(staticInboxProtocol(s.paths, cfg))
	b.WriteString("\n")
	b.WriteString(taskBindingBlock(s.paths.Root, task, taskGoal(), namingProject, lang))
	b.WriteString("\n\n")
	if answer != "" {
		b.WriteString(strings.TrimSpace(answer) + "\n")
	} else {
		b.WriteString(cleanRequestForPrompt(request) + "\n")
	}
	return b.String()
}
