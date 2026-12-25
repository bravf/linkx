//go:build !windows

package main

import (
	"golang.org/x/sys/unix"
	"os"
)

func lockSettings(path string) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e == nil {
		e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if e != nil {
			f.Close()
		}
	}
	return f, e
}
