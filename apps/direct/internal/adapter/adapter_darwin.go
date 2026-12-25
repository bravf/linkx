package adapter

import (
	"fmt"
	"golang.zx2c4.com/wireguard/tun"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"os"
	"os/exec"
	"strings"
)

type native struct {
	tun.Device
	name        string
	v6          netip.Addr
	configured6 bool
}

func command(path string, args ...string) error {
	c := exec.Command(path, args...)
	c.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	if out, e := c.CombinedOutput(); e != nil {
		return fmt.Errorf("%s · %w", strings.TrimSpace(string(out)), e)
	}
	return nil
}
func Create(ip netip.Addr) (Adapter, error) {
	os.Unsetenv("WG_TUN_NAME_FILE")
	d, e := tun.CreateTUN("utun", netipc.MTU)
	if e != nil {
		return nil, e
	}
	name, e := d.Name()
	if e == nil {
		e = command("/sbin/ifconfig", name, "inet", ip.String(), ip.String(), "netmask", "255.255.255.255", "up")
	}
	if e != nil {
		d.Close()
		return nil, e
	}
	return &native{Device: d, name: name, v6: netipc.Source6(ip)}, nil
}
func (d *native) Add(ip netip.Prefix) error {
	if ip.Addr().Is6() && !d.configured6 {
		if e := command("/sbin/ifconfig", d.name, "inet6", d.v6.String(), "prefixlen", "128", "alias"); e != nil {
			return e
		}
		d.configured6 = true
	}
	return d.route("add", ip)
}
func (d *native) Remove(ip netip.Prefix) error {
	return d.route("delete", ip)
}

func (d *native) route(action string, p netip.Prefix) error {
	if p.Addr().Is6() {
		return command("/sbin/route", "-n", action, "-inet6", "-host", p.Addr().String(), "-interface", d.name)
	}
	kind, value := "-net", p.String()
	if p.Bits() == 32 {
		kind, value = "-host", p.Addr().String()
	}
	return command("/sbin/route", "-n", action, kind, value, "-interface", d.name)
}

func (*native) systemDNS() {}
