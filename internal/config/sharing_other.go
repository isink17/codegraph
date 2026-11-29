//go:build !windows

package config

func sharingViolation(error) bool { return false }
