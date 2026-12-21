//go:build !windows

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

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
	tmp := tokenFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0600); err != nil {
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
	b, err := os.ReadFile(tokenFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
