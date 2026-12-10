package config

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// sealEntropy ties sealed secrets to Fumi: another program of the same user
// has to know it to unseal them.
var sealEntropy = []byte("io.github.bush2021.fumi")

// seal encrypts b with DPAPI for the user signed in to this Windows: a
// secrets.json copied to another machine or user cannot be read there.
// Tests make it fail.
var seal = protect

func protect(b []byte) ([]byte, error) {
	var out windows.DataBlob
	if err := windows.CryptProtectData(blob(b), nil, blob(sealEntropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	return take(out), nil
}

func unseal(b []byte) ([]byte, error) {
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(blob(b), nil, blob(sealEntropy), 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	return take(out), nil
}

func blob(b []byte) *windows.DataBlob {
	d := &windows.DataBlob{Size: uint32(len(b))}
	if len(b) > 0 {
		d.Data = &b[0]
	}
	return d
}

// take copies what DPAPI wrote and frees it.
func take(d windows.DataBlob) []byte {
	if d.Data == nil {
		return []byte{}
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(d.Data)))
	return append([]byte{}, unsafe.Slice(d.Data, d.Size)...)
}
