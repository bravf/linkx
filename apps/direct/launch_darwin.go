package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"linkx.local/direct/internal/netservice"
)

const canManageComponent = true
const servicePlist = "/Library/LaunchDaemons/com.linkx.network.plist"
const serviceExe = "/Library/PrivilegedHelperTools/com.linkx.network"
const serviceSocket = "/var/run/com.linkx.network.sock"

// Injected from the signed, bundled helper by the desktop build.
var componentSHA string
var identity = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	out, err := exec.Command("/usr/bin/codesign", "-d", "--verbose=4", exe).CombinedOutput()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if hash, ok := strings.CutPrefix(line, "CDHash="); ok {
			if b, err := hex.DecodeString(hash); err == nil && len(b) == 20 {
				return hash
			}
		}
	}
	return ""
})

func launchPlist(uid int, hash string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.linkx.network</string>
<key>ProgramArguments</key><array>
<string>%s</string><string>service</string><string>%d</string><string>%s</string>
</array>
<key>KeepAlive</key><true/>
<key>ExitTimeOut</key><integer>30</integer>
<key>Umask</key><integer>63</integer>
</dict></plist>`, serviceExe, uid, hash)
}
func componentStatus() string {
	b, err := os.ReadFile(servicePlist)
	if err != nil {
		return "missing"
	}
	if identity() == "" || !bytes.Equal(bytes.TrimSpace(b), []byte(launchPlist(os.Getuid(), identity()))) {
		return "update"
	}
	if s, e := os.Lstat(serviceSocket); e == nil && s.Mode()&os.ModeSocket != 0 {
		return "ready"
	}
	return "stopped"
}

// No user-controlled text is interpolated into shell syntax. Install into a
// new root-owned staging directory and check the *staged* binary before use.
const authorize = `on run argv
 set cmd to "/usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin /bin/sh -c"
 repeat with part in rest of argv
  set cmd to cmd & " " & quoted form of (contents of part)
 end repeat
 do shell script cmd with administrator privileges with prompt (item 1 of argv)
end run`

const scriptHeader = `set -eu
umask 077
label=com.linkx.network
exe=/Library/PrivilegedHelperTools/com.linkx.network
plist=/Library/LaunchDaemons/com.linkx.network.plist
stop_job() {
 if /bin/launchctl print system/$label >/dev/null 2>&1; then
   /bin/launchctl bootout system/$label
 fi
}
`
const removeScript = scriptHeader + `stop_job
/bin/rm -f "$plist" "$exe" /var/run/com.linkx.network.sock
`
const installScript = scriptHeader + `
dir=/Library/PrivilegedHelperTools
if [ ! -e "$dir" ]; then /bin/mkdir -m 755 "$dir"; fi
for parent in "$dir" /Library/LaunchDaemons; do
 test -d "$parent" && test ! -L "$parent" || exit 1
 test "$(/usr/bin/stat -f %u "$parent")" = 0
 test "$((0$(/usr/bin/stat -f %Lp "$parent") & 022))" -eq 0
done
tmp=$(/usr/bin/mktemp -d "$dir/.linkx.XXXXXXXX")
trap '/bin/rm -f "$tmp/helper" "$tmp/config"; /bin/rmdir "$tmp"' EXIT
/bin/cat "$1" > "$tmp/helper"
test "$(/usr/bin/shasum -a 256 "$tmp/helper" | /usr/bin/awk '{print $1}')" = "$2"
/usr/bin/codesign --verify --strict "$tmp/helper"
/bin/chmod 755 "$tmp/helper"
/usr/bin/printf '%s\n' "$3" > "$tmp/config"
/usr/bin/plutil -lint "$tmp/config"
/bin/chmod 644 "$tmp/config"
stop_job
/bin/mv -f "$tmp/helper" "$exe"
/bin/mv -f "$tmp/config" "$plist"
/bin/launchctl bootstrap system "$plist"
`

func configureComponent(install bool) error {
	args := []string{"-e", authorize, "--"}
	if !install {
		args = append(args, "卸载 LinkX 网络组件。配对与共享设置会保留。", removeScript, "linkx")
	} else {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		helper := filepath.Join(filepath.Dir(exe), "linkx-network")
		b, err := os.ReadFile(helper)
		if err != nil || identity() == "" || os.Getuid() <= 0 || fmt.Sprintf("%x", sha256.Sum256(b)) != componentSHA {
			return netservice.ErrUnavailable
		}
		args = append(args, "安装或更新 LinkX 网络组件。系统将管理此服务，仅在远程访问时配置临时网卡、路由和域名解析。", installScript, "linkx", helper, componentSHA, launchPlist(os.Getuid(), identity()))
	}
	if err := exec.Command("/usr/bin/osascript", args...).Run(); err != nil {
		return errors.New("系统授权已取消或网络组件安装、卸载失败")
	}
	return nil
}

func launchHelper(_ string, args []string) error {
	if status := componentStatus(); status == "missing" || status == "update" {
		if err := configureComponent(true); err != nil {
			return err
		}
	}
	for range 50 {
		c, err := net.DialTimeout("unix", serviceSocket, time.Second)
		if err == nil {
			raw, e := c.(*net.UnixConn).SyscallConn()
			root := false
			if e == nil {
				e = raw.Control(func(fd uintptr) {
					cred, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
					root = e == nil && cred.Uid == 0
				})
			}
			if e != nil || !root {
				c.Close()
				return netservice.ErrUnavailable
			}
			return netservice.Request(c, args)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return netservice.ErrUnavailable
}
