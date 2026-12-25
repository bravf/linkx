//go:build desktop

package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"linkx.local/direct/internal/easytier"
	"unsafe"
)

//export LinkXVerifyEngine
func LinkXVerifyEngine() C.int {
	if easytier.Bundled() != nil {
		return 1
	}
	return 0
}

//export LinkXCall
func LinkXCall(input *C.char) *C.char {
	return C.CString(string(processJSON([]byte(C.GoString(input)))))
}

//export LinkXFree
func LinkXFree(p *C.char) { C.free(unsafe.Pointer(p)) }
