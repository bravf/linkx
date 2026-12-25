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
# A successful bootout only schedules removal. Treat only launchctl's
# "service not found" as absence, never a query or permission failure.
job_loaded() {
 if /bin/launchctl print system/$label >/dev/null 2>&1; then
   return 0
 else
   rc=$?
   [ "$rc" -eq 113 ] || exit "$rc"
   return 1
 fi
}
stop_job() {
 if job_loaded; then
   /bin/launchctl bootout system/$label
   # Allow the 30 s ExitTimeOut plus a margin for launchd cleanup.
   remaining=175
   while job_loaded; do
     [ "$remaining" -gt 0 ] || { echo LINKX_STOP_TIMEOUT >&2; exit 1; }
     remaining=$((remaining - 1))
     /bin/sleep 0.2
   done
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
# A bootstrap can still race launchd bookkeeping. Retry only while
# unregistered, in the same authorization, without another bootout.
for delay in 0.1 0.2 0.4 0.8 1.6; do
 if /bin/launchctl bootstrap system "$plist"; then
   break
 fi
 /bin/sleep "$delay"
 if job_loaded; then break; fi
done
job_loaded || { echo LINKX_START_FAILED >&2; exit 1; }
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
			return componentIssue("网络组件校验失败，请重新安装官方安装包。")
		}
		args = append(args, "安装或更新 LinkX 网络组件。系统将管理此服务，仅在远程访问时配置临时网卡、路由和域名解析。", installScript, "linkx", helper, componentSHA, launchPlist(os.Getuid(), identity()))
	}
	if out, err := exec.Command("/usr/bin/osascript", args...).CombinedOutput(); err != nil {
		switch {
		case bytes.Contains(out, []byte("LINKX_STOP_TIMEOUT")):
			return componentIssue("旧网络组件尚未退出，请稍后在设置中重试。")
		case bytes.Contains(out, []byte("LINKX_START_FAILED")):
			return componentIssue("网络组件未能在 macOS 注册，请在设置中修复组件。")
		case bytes.Contains(out, []byte("(-128)")):
			return componentIssue("已取消网络组件授权。需要远程访问时，请在设置中重试。")
		default:
			return componentIssue("网络组件操作失败，请检查管理员授权后在设置中重试。")
		}
	}
	if install {
		// Also check manual repairs when no share is currently active.
		c, err := waitForHelper(serviceSocket, 10*time.Second)
		if err != nil {
			return componentIssue("网络组件已注册，但未能正常启动，请在设置中重试。")
		}
		c.Close()
	}
	return nil
}

// Never send session credentials until the kernel identifies the peer as root.
func waitForHelper(path string, limit time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(limit)
	for {
		c, err := net.DialTimeout("unix", path, time.Second)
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
				return nil, netservice.ErrUnavailable
			}
			return c, nil
		}
		if !errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ECONNREFUSED) && !errors.Is(err, unix.EACCES) {
			return nil, err
		}
		if time.Until(deadline) <= 0 {
			return nil, err
		}
		time.Sleep(min(200*time.Millisecond, time.Until(deadline)))
	}
}

func connectHelper(status string, dial func(time.Duration) (net.Conn, error), repair func() error) (net.Conn, error) {
	if status == "ready" || status == "stopped" {
		// Give KeepAlive a chance to recover before asking for authorization.
		c, err := dial(2 * time.Second)
		if err == nil || (!errors.Is(err, unix.ENOENT) && !errors.Is(err, unix.ECONNREFUSED)) {
			return c, err
		}
	}
	if err := repair(); err != nil {
		return nil, err
	}
	return dial(2 * time.Second)
}

func launchHelper(_ string, args []string) error {
	c, err := connectHelper(componentStatus(), func(limit time.Duration) (net.Conn, error) {
		return waitForHelper(serviceSocket, limit)
	}, func() error { return configureComponent(true) })
	if err != nil {
		return err
	}
	return netservice.Request(c, args)
}
