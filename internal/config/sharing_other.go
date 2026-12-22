//go:build !windows

package config

import "os"

func sharingViolation(error) bool { return false }

func cg160Diag(string, string, error, error, *os.File) {}
