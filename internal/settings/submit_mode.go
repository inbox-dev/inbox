package settings

import (
	"fmt"
	"strings"
)

// EffectiveSubmitMode returns "manual" or "quiet". When submit_mode is unset,
// Obsidian workspaces default to "manual" so auto-save drafts are not sent
// prematurely, while other editors keep "quiet" for backward compatibility.
func (c Config) EffectiveSubmitMode() string {
	switch strings.ToLower(strings.TrimSpace(c.SubmitMode)) {
	case "manual":
		return "manual"
	case "quiet":
		return "quiet"
	default:
		if strings.EqualFold(strings.TrimSpace(c.Editor), "obsidian") {
			return "manual"
		}
		return "quiet"
	}
}

// IsManualSubmit reports whether file-based quiet auto-submission is disabled
// in favor of explicit client/API submission (or trailing /send marker).
func (c Config) IsManualSubmit() bool {
	return c.EffectiveSubmitMode() == "manual"
}

func validateEditorAndSubmit(c Config) error {
	if strings.ContainsAny(c.Editor, "\r\n\x00") {
		return fmt.Errorf("editor contains a control character")
	}
	if c.SubmitMode != "" && c.SubmitMode != "quiet" && c.SubmitMode != "manual" {
		return fmt.Errorf("submit_mode must be quiet or manual")
	}
	if c.ViewStyle != "" && c.ViewStyle != "natural" && c.ViewStyle != "plain" && c.ViewStyle != "numbered" {
		return fmt.Errorf("view_style must be natural, plain, or numbered")
	}
	return nil
}
