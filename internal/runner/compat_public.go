//go:build !boxcompat

package runner

import (
	"context"
	"encoding/json"
	"os"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const boxBuild = false

func turnConfig(_ settings.Config, _, model, effort string) (string, string, string) {
	return model, effort, "default"
}

func applyCompatibilityOptions(settings.Config, string, string, *executor.RunSpec) {}
func compatibilityContract(settings.Config) string                                 { return "" }
func configureCompatibilityNaming(cfg settings.Config) settings.Config             { return cfg }
func (s *Service) receiveNew(context.Context)                                      {}
func (s *Service) boxFaultFallback() (settings.Config, bool)                       { return settings.Config{}, false }
func (s *Service) syncSystemFaults(settings.Config) error                          { return nil }
func recoverBoxCreatingAttachments(string) error                                   { return nil }
func clearCompatibilityCapture(settings.Config, string) error                      { return nil }
func goalProject(string, string) (string, error)                                   { return "", nil }
func boxRecentlySeen(string, string) (bool, error)                                 { return false, nil }
func boxRemember(string, string) error                                             { return nil }
func boxControlWord(text string) string                                            { return text }
func boxModelAlias(string, settings.Config) (string, string, bool)                 { return "", "", false }
func takeWaitingAttachments(_, _ string, text string, _ time.Duration) (string, []string, error) {
	return text, nil, nil
}
func restoreWaitingAttachments(string, []string) error                          { return nil }
func sweepAttachTray(string, time.Duration)                                     {}
func (s *Service) recordWordUse(settings.Config, string, string, string)        {}
func boxWordInstruction(settings.Config, string, string) string                 { return "" }
func boxWordStaticRule(settings.Config, string) string                          { return "" }
func (s *Service) withWordCues(_ settings.Config, _ string, text []byte) []byte { return text }
func tailBoxStream(string, *os.File, <-chan struct{}) error                     { return nil }
func watchAgyProgress(context.Context, string, *eventState)                     {}
func truncateRunes(text string, _ int) string                                   { return text }
func (s *Service) finishCompatibilityAgy(settings.Config, string, string, string, workspace.Meta, *eventState, error) bool {
	return false
}
func (s *Service) adoptProcess(context.Context, settings.Config, workspace.Task, workspace.Meta) error {
	return nil
}
func persistedEventState(string, workspace.Meta) *eventState                 { return nil }
func compatibilityEvent(string, []byte) (string, map[string]json.RawMessage) { return "", nil }
func (state *eventState) observeExecution(string, string, map[string]json.RawMessage) (bool, bool) {
	return false, false
}
func (s *Service) persistExecutionConfirmation(string, string, *eventState, settings.Config, bool) {}
func (s *Service) persistExecutionConfirmationLocked(string, string, *eventState, settings.Config, bool) {
}
func executionLine(settings.Config, string, workspace.Meta) string { return "" }

type boxProgressState struct{}

func newBoxProgressState() *boxProgressState { return nil }
func boxProgressEvent(string, string, map[string]json.RawMessage, *boxProgressState) ([]string, []string) {
	return nil, nil
}
func writeBoxProgress(string, []string) error { return nil }
