package builtin

import (
	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/executor/codex"
	"github.com/inbox-dev/inbox/internal/executor/grok"
	"github.com/inbox-dev/inbox/internal/executor/pi"
)

func NewRegistry() *executor.Registry {
	r := executor.NewRegistry()
	for _, e := range []executor.Executor{codex.Executor{}, agy.Executor{}, grok.Executor{}, pi.Executor{}} {
		if err := r.Register(e); err != nil {
			panic(err)
		}
	}
	return r
}
