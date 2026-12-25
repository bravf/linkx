//go:build !darwin && !windows

package adapter

import (
	"errors"
	"net/netip"
)

const zonePort = 0

func lookupApex(string) ([]netip.Addr, error)   { return nil, errors.New("unsupported") }
func syncZones([]string, int) ([]string, error) { return nil, errors.New("unsupported") }
