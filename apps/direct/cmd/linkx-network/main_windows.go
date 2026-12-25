package main

import (
	"context"
	"errors"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"linkx.local/direct/internal/netservice"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type networkService struct{ desktop string }

func (n networkService) authorized(c net.Conn) bool {
	pid, err := netservice.PipePID(c, false)
	if err != nil || pid == 0 {
		return false
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(proc)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(proc, 0, &buf[0], &size) != nil {
		return false
	}
	return strings.EqualFold(windows.UTF16ToString(buf[:size]), n.desktop)
}

func (n networkService) Execute(_ []string, requests <-chan svc.ChangeRequest, out chan<- svc.Status) (bool, uint32) {
	out <- svc.Status{State: svc.StartPending}
	// Local interactive users can read and write data, never create server instances.
	ln, err := winio.ListenPipe(netservice.Pipe, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12008b;;;IU)"})
	if err != nil {
		return true, 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); netservice.Serve(ctx, ln, n.authorized, session) }()
	status := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	out <- status
	for {
		select {
		case <-done:
			return true, 2
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				out <- status
			case svc.Stop, svc.Shutdown:
				out <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}

func serviceMain(args []string) error {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFilesX64, 0)
	if err != nil {
		return err
	}
	base := filepath.Join(root, "LinkX")
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(exe, filepath.Join(base, "linkx-network.exe")) || len(args) != 1 {
		return netservice.ErrUnavailable
	}
	path, err := filepath.EvalSymlinks(exe)
	if err != nil || !strings.EqualFold(path, exe) {
		return netservice.ErrUnavailable
	}
	if args[0] == "service" {
		return svc.Run(netservice.Name, networkService{filepath.Join(base, "linkx-desktop.exe")})
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	switch args[0] {
	case "install":
		s, err := m.CreateService(netservice.Name, exe, mgr.Config{StartType: mgr.StartAutomatic, DisplayName: "LinkX Network", Description: "LinkX 远程访问网络组件，仅在已授权的客户端会话中配置临时路由。"}, "service")
		if err != nil {
			return err
		}
		defer s.Close()
		if err = s.Start(); err != nil {
			s.Delete()
			return err
		}
		for i := 0; i < 80; i++ {
			status, err := s.Query()
			if err != nil {
				return err
			}
			if status.State == svc.Running {
				return nil
			}
			if status.State == svc.Stopped {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		s.Control(svc.Stop)
		s.Delete()
		return netservice.ErrUnavailable
	case "uninstall":
		s, err := m.OpenService(netservice.Name)
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		if err != nil {
			return err
		}
		defer s.Close()
		cfg, err := s.Config()
		if err != nil || !strings.EqualFold(cfg.BinaryPathName, windows.EscapeArg(exe)+" service") {
			return netservice.ErrUnavailable
		}
		for i := 0; i < 160; i++ {
			status, err := s.Query()
			if err != nil {
				return err
			}
			if status.State == svc.Stopped {
				return s.Delete()
			}
			if status.State == svc.Running {
				if _, err = s.Control(svc.Stop); err != nil {
					return err
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	return netservice.ErrUnavailable
}
