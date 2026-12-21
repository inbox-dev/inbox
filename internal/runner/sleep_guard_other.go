//go:build !darwin

package runner

type sleepGuard struct{}

func (g *sleepGuard) sync(int) {}
