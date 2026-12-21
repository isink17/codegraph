//go:build !windows

package store

func isReparsePoint(string) bool { return false }
