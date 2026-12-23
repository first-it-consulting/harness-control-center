//go:build !linux

package main

import "errors"

// halt is for guests (Linux) only.
func halt(bool) error { return errors.New("only a Linux guest can end itself") }
