package studio

import (
	"runtime"
	"slices"
	"unsafe"

	"golang.org/x/sys/windows"
)

func (s *Studio) sealSecret(id string, data []byte) ([]byte, error) {
	return windowsSecret(id, data, true)
}

func (s *Studio) openSecret(id string, data []byte) ([]byte, error) {
	return windowsSecret(id, data, false)
}

func windowsSecret(id string, data []byte, encrypt bool) ([]byte, error) {
	entropy := []byte(id)
	input := windows.DataBlob{
		Size: uint32(len(data)),
		Data: unsafe.SliceData(data),
	}
	salt := windows.DataBlob{
		Size: uint32(len(entropy)),
		Data: unsafe.SliceData(entropy),
	}
	var output windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&input, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	} else {
		err = windows.CryptUnprotectData(&input, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	}
	runtime.KeepAlive(data)
	runtime.KeepAlive(entropy)
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	bytes := unsafe.Slice(output.Data, output.Size)
	defer clear(bytes)
	return slices.Clone(bytes), nil
}
