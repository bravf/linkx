package adapter

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"os"
	"path/filepath"
)

type native struct {
	tun.Device
	luid        winipcfg.LUID
	v6          netip.Addr
	configured6 bool
}

func Create(ip netip.Addr) (Adapter, error) {
	path, e := os.Executable()
	if e != nil {
		return nil, e
	}
	dll, e := os.ReadFile(filepath.Join(filepath.Dir(path), "wintun.dll"))
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(dll)) != "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce" {
		return nil, errors.New("Wintun 组件校验失败，请重新安装 LinkX")
	}
	tun.WintunTunnelType = "LinkX"
	d, e := tun.CreateTUN("LinkX", netipc.MTU)
	if e != nil {
		return nil, e
	}
	luid := winipcfg.LUID(d.(*tun.NativeTun).LUID())
	row, e := luid.IPInterface(windows.AF_INET)
	if e == nil {
		row.DadTransmits = 0
		row.NLMTU = netipc.MTU
		row.UseAutomaticMetric = false
		row.Metric = 5
		e = row.Set()
	}
	if e == nil {
		e = luid.SetIPAddressesForFamily(windows.AF_INET, []netip.Prefix{netip.PrefixFrom(ip, 32)})
	}
	if e != nil {
		d.Close()
		return nil, e
	}
	return &native{Device: d, luid: luid, v6: netipc.Source6(ip)}, nil
}
func (d *native) Add(ip netip.Prefix) error {
	if ip.Addr().Is6() {
		if !d.configured6 {
			row, e := d.luid.IPInterface(windows.AF_INET6)
			if e != nil {
				return e
			}
			row.DadTransmits = 0
			row.NLMTU = netipc.MTU
			row.UseAutomaticMetric = false
			row.Metric = 5
			if e = row.Set(); e != nil {
				return e
			}
			if e = d.luid.AddIPAddress(netip.PrefixFrom(d.v6, 128)); e != nil {
				return e
			}
			d.configured6 = true
		}
		return d.luid.AddRoute(ip, netip.IPv6Unspecified(), 1)
	}
	return d.luid.AddRoute(ip, netip.IPv4Unspecified(), 1)
}
func (d *native) Remove(ip netip.Prefix) error {
	if ip.Addr().Is6() {
		return d.luid.DeleteRoute(ip, netip.IPv6Unspecified())
	}
	return d.luid.DeleteRoute(ip, netip.IPv4Unspecified())
}

func (*native) systemDNS() {}
