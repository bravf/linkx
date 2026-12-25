package adapter

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"linkx.local/direct/internal/netipc"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const zonePort = 53

func lookupApex(string) ([]netip.Addr, error) { return nil, errors.New("仅匹配子域名") }
func syncZones(want []string, port int) ([]string, error) {
	dir, e := windows.GetSystemDirectory()
	if e != nil {
		return nil, e
	}
	var args []string
	for _, p := range want {
		if port != 53 || !strings.HasPrefix(p, "*.") || !netipc.ValidPattern(p) {
			return nil, errors.New("通配范围无效")
		}
		args = append(args, "'"+p[1:]+"'")
	}
	// The only interpolated tokens are validated ASCII DNS labels. Do not
	// replace other NRPT policies or change an adapter's default DNS servers.
	script := "$want=@(" + strings.Join(args, ",") + ")\n" + `
 $ErrorActionPreference='Stop'
 $tag='LinkX scoped DNS v1'
 $rules=@(Get-DnsClientNrptRule)
 $managed=@($rules | Where-Object { $_.Comment -eq $tag -and $_.NameServers -eq '127.0.0.1' })
 foreach($r in $managed){if($want -notcontains @($r.Namespace)[0]){Remove-DnsClientNrptRule -Name $r.Name -Force}}
 foreach($z in $want){
  if($rules | Where-Object { $_.Namespace -contains $z -and $_.Comment -ne $tag }){throw 'Existing rule'}
 }
 $added=@()
 try {
 foreach($z in $want){
  if(-not ($managed | Where-Object { $_.Namespace -contains $z })){
   $added+=@(Add-DnsClientNrptRule -Namespace $z -NameServers '127.0.0.1' -Comment $tag -PassThru)
  }
 }
 } catch {
  foreach($r in $added){Remove-DnsClientNrptRule -Name $r.Name -Force}
  throw
 }
 `
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, filepath.Join(dir, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if c.Run() != nil {
		return nil, errors.New("Windows 域名解析策略未生效")
	}
	return want, nil
}
