//go:build !darwin && !windows

package adapter

import "os"

func replaceNames(path, tmp string) error { return os.Rename(tmp, path) }
