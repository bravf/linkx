package netservice

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"net"
)

const Name = "LinkXNetwork"
const Pipe = `\\.\pipe\LinkX.Network.v1`

func Status() (svc.Status, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return svc.Status{}, err
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(Name)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return svc.Status{}, err
	}
	s := mgr.Service{Name: Name, Handle: h}
	defer s.Close()
	return s.Query()
}

func PipePID(c net.Conn, server bool) (uint32, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return 0, ErrUnavailable
	}
	var pid uint32
	fn := windows.GetNamedPipeClientProcessId
	if server {
		fn = windows.GetNamedPipeServerProcessId
	}
	err := fn(windows.Handle(f.Fd()), &pid)
	return pid, err
}
