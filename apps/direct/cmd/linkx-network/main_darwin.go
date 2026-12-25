package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <stdlib.h>
#include <bsm/audit.h>

// Resolve the actual connected process using the kernel's audit token.
// A PID alone may be reused between accepting a connection and validation.
static int validClient(int fd, const char *hash) {
 audit_token_t t;
 socklen_t n=sizeof(t);
 if(getsockopt(fd,SOL_LOCAL,LOCAL_PEERTOKEN,&t,&n)!=0||n!=sizeof(t))return 0;
 CFDataRef token=CFDataCreate(NULL,(const UInt8 *)&t,sizeof(t));
 if(!token)return 0;
 const void *keys[]={kSecGuestAttributeAudit},*values[]={token};
 CFDictionaryRef attrs=CFDictionaryCreate(NULL,keys,values,1,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 CFRelease(token);
 if(!attrs)return 0;
 SecCodeRef code=NULL;
 OSStatus status=SecCodeCopyGuestWithAttributes(NULL,attrs,kSecCSDefaultFlags,&code);
 CFRelease(attrs);
 if(status!=errSecSuccess)return 0;
 CFStringRef expression=CFStringCreateWithFormat(NULL,NULL,CFSTR("cdhash H\"%s\""),hash);
 SecRequirementRef req=NULL;
 if(expression && SecRequirementCreateWithString(expression,kSecCSDefaultFlags,&req)==errSecSuccess){
   status=SecCodeCheckValidity(code,kSecCSDefaultFlags,req);
   CFRelease(req);
 }else status=errSecParam;
 if(expression)CFRelease(expression);
 CFRelease(code);
 return status==errSecSuccess;
}
*/
import "C"
import (
	"context"
	"encoding/hex"
	"golang.org/x/sys/unix"
	"linkx.local/direct/internal/netservice"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"unsafe"
)

const socket = "/var/run/com.linkx.network.sock"

func permitted(c net.Conn, uid uint32, hash string) bool {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return false
	}
	str := C.CString(hash)
	defer C.free(unsafe.Pointer(str))
	ok := false
	err = raw.Control(func(fd uintptr) {
		cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		ok = err == nil && cred.Uid == uid && C.validClient(C.int(fd), str) == 1
	})
	return err == nil && ok
}

func serviceMain(args []string) error {
	if os.Geteuid() != 0 || len(args) != 3 || args[0] != "service" {
		return netservice.ErrUnavailable
	}
	uid, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil || uid == 0 {
		return netservice.ErrUnavailable
	}
	hash, err := hex.DecodeString(args[2])
	if err != nil || len(hash) != 20 {
		return netservice.ErrUnavailable
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	if info, err := os.Lstat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(socket); err != nil {
			return err
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer ln.Close()
	if err = os.Chmod(socket, 0600); err != nil {
		return err
	}
	if err = os.Chown(socket, int(uid), -1); err != nil {
		return err
	}
	return netservice.Serve(ctx, ln, func(c net.Conn) bool { return permitted(c, uint32(uid), args[2]) }, session)
}
