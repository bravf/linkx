//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework CFNetwork -framework CoreFoundation
#include <CFNetwork/CFNetwork.h>
#include <stdlib.h>
static int linkxWebsiteProxy(const char *value, char *host, int *port) {
 CFURLRef url=CFURLCreateWithBytes(NULL,(const UInt8 *)value,strlen(value),kCFStringEncodingUTF8,NULL);
 if(!url) return -1;
 CFDictionaryRef settings=CFNetworkCopySystemProxySettings();
 CFArrayRef list=settings?CFNetworkCopyProxiesForURL(url,settings):NULL;
 CFRelease(url);
 if(settings)CFRelease(settings);
 if(!list)return -1;
 int result=-1;
 if(CFArrayGetCount(list)>0){
   CFDictionaryRef item=CFArrayGetValueAtIndex(list,0);
   CFStringRef type=CFDictionaryGetValue(item,kCFProxyTypeKey);
   if(type && CFEqual(type,kCFProxyTypeNone))result=0;
   else if(type && (CFEqual(type,kCFProxyTypeAutoConfigurationURL)||CFEqual(type,kCFProxyTypeAutoConfigurationJavaScript)))result=-2;
   else if(type && (CFEqual(type,kCFProxyTypeHTTP)||CFEqual(type,kCFProxyTypeHTTPS)||CFEqual(type,kCFProxyTypeSOCKS))){
     CFStringRef h=CFDictionaryGetValue(item,kCFProxyHostNameKey);
     CFNumberRef p=CFDictionaryGetValue(item,kCFProxyPortNumberKey);
     if(h && p && CFStringGetCString(h,host,256,kCFStringEncodingUTF8) && CFNumberGetValue(p,kCFNumberIntType,port))
       result=CFEqual(type,kCFProxyTypeSOCKS)?2:1;
   }
 }
 CFRelease(list);return result;
}
*/
import "C"
import "unsafe"

func systemProxy(host string, port int) (proxyRoute, error) {
	scheme := "https"
	if port == 80 {
		scheme = "http"
	}
	u := C.CString(scheme + "://" + host + "/")
	defer C.free(unsafe.Pointer(u))
	var name [256]C.char
	var number C.int
	switch C.linkxWebsiteProxy(u, &name[0], &number) {
	case 0:
		return proxyRoute{}, nil
	case 1:
		return newProxyRoute("http", C.GoString(&name[0]), int(number))
	case 2:
		return newProxyRoute("socks5", C.GoString(&name[0]), int(number))
	case -2:
		return proxyRoute{}, errPAC
	}
	return proxyRoute{}, errProxyConfig
}
