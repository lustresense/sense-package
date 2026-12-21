//go:build windows

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modCrypt32          = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtect    = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotect  = modCrypt32.NewProc("CryptUnprotectData")
	modKernel32Secret   = syscall.NewLazyDLL("kernel32.dll")
	procLocalFreeSecret = modKernel32Secret.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(d []byte) *dataBlob {
	if len(d) == 0 {
		return &dataBlob{}
	}
	return &dataBlob{
		cbData: uint32(len(d)),
		pbData: &d[0],
	}
}

func (b *dataBlob) toBytes() []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

func dpapiProtect(plain []byte) ([]byte, error) {
	var out dataBlob
	r1, _, err := procCryptProtect.Call(
		uintptr(unsafe.Pointer(newBlob(plain))),
		0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, err
	}
	defer procLocalFreeSecret.Call(uintptr(unsafe.Pointer(out.pbData)))
	return out.toBytes(), nil
}

func dpapiUnprotect(cipher []byte) ([]byte, error) {
	var out dataBlob
	r1, _, err := procCryptUnprotect.Call(
		uintptr(unsafe.Pointer(newBlob(cipher))),
		0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 == 0 {
		return nil, err
	}
	defer procLocalFreeSecret.Call(uintptr(unsafe.Pointer(out.pbData)))
	return out.toBytes(), nil
}

func SaveTunnelToken(tokenFile, token string) error {
	token = strings.TrimSpace(token)
	if tokenFile == "" {
		tokenFile = DefaultTokenFilePath()
	}
	if token == "" {
		_ = os.Remove(tokenFile)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(tokenFile), 0700); err != nil {
		return err
	}
	enc, err := dpapiProtect([]byte(token))
	if err != nil {
		return err
	}
	tmp := tokenFile + ".tmp"
	if err := os.WriteFile(tmp, enc, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, tokenFile)
}

func LoadTunnelToken(tokenFile string) (string, error) {
	if env := strings.TrimSpace(os.Getenv("DEVBRIDGE_TUNNEL_TOKEN")); env != "" {
		return env, nil
	}
	if tokenFile == "" {
		tokenFile = DefaultTokenFilePath()
	}
	enc, err := os.ReadFile(tokenFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	dec, err := dpapiUnprotect(enc)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(dec)), nil
}
