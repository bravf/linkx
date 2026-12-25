//go:build !darwin && !windows

package main

import "errors"

func bindInterface(uintptr, int, bool) error { return errors.New("unsupported platform") }
