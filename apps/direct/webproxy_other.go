//go:build (!windows && !darwin) || (darwin && !cgo)

package main

func systemProxy(host string, port int) (proxyRoute, error) { return proxyRoute{}, errProxyConfig }
