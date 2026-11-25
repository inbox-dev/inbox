//go:build !boxcompat

package settings

const boxBuild = false

// CompatFields is empty in the public build.
type CompatFields struct{}

func (CompatFields) BoxMode() bool      { return false }
func (CompatFields) ReceiptModes() bool { return false }

func modeChangeMessage(pick func(string, string) string) string {
	return pick("Controls execution mode.", "用于控制执行模式。")
}
