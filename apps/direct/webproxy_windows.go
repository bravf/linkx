package main

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

var currentProxy = windows.NewLazySystemDLL("winhttp.dll").NewProc("WinHttpGetIEProxyConfigForCurrentUser")
var freeProxy = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")

func systemProxy(host string, port int) (proxyRoute, error) {
	var cfg struct {
		auto               int32
		pac, proxy, bypass *uint16
	}
	ok, _, err := currentProxy.Call(uintptr(unsafe.Pointer(&cfg)))
	if ok == 0 {
		if err == windows.ERROR_FILE_NOT_FOUND {
			return proxyRoute{}, nil
		}
		return proxyRoute{}, errProxyConfig
	}
	for _, field := range []*uint16{cfg.pac, cfg.proxy, cfg.bypass} {
		if field != nil {
			defer freeProxy.Call(uintptr(unsafe.Pointer(field)))
		}
	}
	if cfg.pac != nil || cfg.auto != 0 && cfg.proxy == nil {
		return proxyRoute{}, errPAC
	}
	return staticProxy(host, port, windows.UTF16PtrToString(cfg.proxy), windows.UTF16PtrToString(cfg.bypass))
}
