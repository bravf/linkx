package adapter

import (
	"net/netip"
	"os"
)

func (d *native) SyncNames(req map[string]netip.Addr) (map[string]bool, error) {
	return writeNames("/private/etc/hosts", req)
}
func replaceNames(path, tmp string) error { return os.Rename(tmp, path) }
