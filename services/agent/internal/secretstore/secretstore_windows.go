//go:build windows

package secretstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platformMasterKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "master-key.dpapi")
	entropyValue := sha256.Sum256([]byte("RelayPrint\x00" + filepath.Clean(dataDir)))
	entropy := blob(entropyValue[:])
	protected, err := os.ReadFile(path)
	if err == nil {
		input := blob(protected)
		var output windows.DataBlob
		if err := windows.CryptUnprotectData(&input, nil, &entropy, 0, nil, 0, &output); err != nil {
			return nil, fmt.Errorf("unprotect RelayPrint master key: %w", err)
		}
		defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
		return decodeKey(string(unsafe.Slice(output.Data, output.Size)))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read protected master key: %w", err)
	}
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	plain := []byte(encodeKey(key))
	input := blob(plain)
	var output windows.DataBlob
	if err := windows.CryptProtectData(&input, nil, &entropy, 0, nil, 0, &output); err != nil {
		return nil, fmt.Errorf("protect RelayPrint master key: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, unsafe.Slice(output.Data, output.Size), 0o600); err != nil {
		return nil, fmt.Errorf("write protected master key: %w", err)
	}
	return key, nil
}

func blob(value []byte) windows.DataBlob {
	if len(value) == 0 {
		return windows.DataBlob{}
	}
	return windows.DataBlob{Size: uint32(len(value)), Data: &value[0]}
}
