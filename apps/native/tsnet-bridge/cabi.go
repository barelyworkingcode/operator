//go:build cgo

package main

/*
#include <stdlib.h>
#include <stdint.h>
*/
import "C"

import (
	"encoding/json"
	"unsafe"
)

type startResponse struct {
	Handle int64  `json:"handle,omitempty"`
	Error  string `json:"error,omitempty"`
}

type actionResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func goString(s *C.char) string {
	if s == nil {
		return ""
	}
	return C.GoString(s)
}

func marshalCString(v any) *C.char {
	b, err := json.Marshal(v)
	if err != nil {
		return C.CString(`{"error":"marshal failure"}`)
	}
	return C.CString(string(b))
}

//export op_tsnet_start
func op_tsnet_start(hostname, stateDir, authKey, controlURL *C.char) *C.char {
	handle, err := startInstance(
		goString(hostname),
		goString(stateDir),
		goString(authKey),
		goString(controlURL),
	)
	if err != nil {
		return marshalCString(startResponse{Error: err.Error()})
	}
	return marshalCString(startResponse{Handle: handle})
}

//export op_tsnet_status
func op_tsnet_status(handle C.int64_t) *C.char {
	return marshalCString(getStatus(int64(handle)))
}

//export op_tsnet_stop
func op_tsnet_stop(handle C.int64_t) *C.char {
	if err := stopInstance(int64(handle)); err != nil {
		return marshalCString(actionResponse{OK: false, Error: err.Error()})
	}
	return marshalCString(actionResponse{OK: true})
}

//export op_tsnet_rebind
func op_tsnet_rebind(handle C.int64_t) *C.char {
	if err := rebindInstance(int64(handle)); err != nil {
		return marshalCString(actionResponse{OK: false, Error: err.Error()})
	}
	return marshalCString(actionResponse{OK: true})
}

//export op_tsnet_logout
func op_tsnet_logout(handle C.int64_t) *C.char {
	if err := logoutInstance(int64(handle)); err != nil {
		return marshalCString(actionResponse{OK: false, Error: err.Error()})
	}
	return marshalCString(actionResponse{OK: true})
}

//export op_tsnet_mockup_proxy
func op_tsnet_mockup_proxy(handle C.int64_t, target *C.char) *C.char {
	p, err := mockupProxy(int64(handle), goString(target))
	if err != nil {
		return marshalCString(MockupProxy{Error: err.Error()})
	}
	return marshalCString(p)
}

//export op_tsnet_free
func op_tsnet_free(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}
