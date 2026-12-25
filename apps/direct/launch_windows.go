package main

import (
	"context"
	"errors"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"linkx.local/direct/internal/netservice"
	"time"
)

func componentStatus() string {
	s, err := netservice.Status()
	if err != nil {
		return "missing"
	}
	if s.State == svc.Running {
		return "ready"
	}
	return "stopped"
}
func configureComponent(bool) error {
	return errors.New("请使用 LinkX 安装程序管理 Windows 网络服务")
}

const canManageComponent = false

func launchHelper(_ string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		s, err := netservice.Status()
		if err != nil || s.State == svc.Stopped {
			return netservice.ErrUnavailable
		}
		if s.State == svc.Running && s.ProcessId != 0 {
			// Do not request FILE_CREATE_PIPE_INSTANCE or impersonation rights.
			c, err := winio.DialPipeAccess(ctx, netservice.Pipe, windows.GENERIC_READ|windows.FILE_WRITE_DATA)
			if err == nil {
				pid, err := netservice.PipePID(c, true)
				if err != nil || pid != s.ProcessId {
					c.Close()
					return netservice.ErrUnavailable
				}
				return netservice.Request(c, args)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return netservice.ErrUnavailable
}
