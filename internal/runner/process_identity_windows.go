//go:build windows

package runner

func processIdentity(pid int) string               { return "" }
func processMatches(pid int, identity string) bool { return false }
func stopOwnedProcess(pid int, identity string)    {}
