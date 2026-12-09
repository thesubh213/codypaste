//go:build windows

package securestore

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dpapiAvailable reports whether Windows DPAPI can protect data for the
// current user. It needs no service, no keyring daemon, and no network.
func dpapiAvailable() bool { return true }

// dpapiProtect wraps plaintext in a DPAPI blob bound to the current user.
func dpapiProtect(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("cannot protect an empty secret")
	}
	in := windows.DataBlob{Size: uint32(len(plain)), Data: &plain[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	data := make([]byte, out.Size)
	copy(data, unsafe.Slice(out.Data, int(out.Size)))
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return data, nil
}

// dpapiUnprotect unwraps a DPAPI blob. It fails for blobs from another user,
// another machine, or a tampered file.
func dpapiUnprotect(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, errors.New("empty DPAPI blob")
	}
	in := windows.DataBlob{Size: uint32(len(blob)), Data: &blob[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, 0, &out); err != nil {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	data := make([]byte, out.Size)
	copy(data, unsafe.Slice(out.Data, int(out.Size)))
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return data, nil
}
