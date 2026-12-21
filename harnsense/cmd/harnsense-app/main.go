//go:build windows

package main

import (
	"os"
	"strings"

	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/lifecycle"
	"github.com/lustresense/harnsense/internal/ui"
	"github.com/lustresense/harnsense/internal/winutil"
)

func main() {
	args := os.Args[1:]
	var dataDir string
	openCalibrate := false
	startMinimized := false
	sweepOnce := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--calibrate":
			openCalibrate = true
		case "--minimized":
			startMinimized = true
		case "--sweep-once":
			sweepOnce = true
		case "--data-dir":
			if i+1 < len(args) {
				dataDir = args[i+1]
				i++
			}
		default:
			if strings.HasPrefix(args[i], "--data-dir=") {
				dataDir = strings.TrimPrefix(args[i], "--data-dir=")
			}
		}
	}

	cfg, err := config.Load(dataDir)
	if err != nil {
		return
	}

	// Silent background sweep mode (invoked by Windows Task Scheduler with zero CMD popup)
	if sweepOnce {
		_, _ = lifecycle.RunSweep(cfg, false)
		return
	}

	// Single-instance guard
	mutex, ok := winutil.AcquireSingleInstance("Local\\Lustresense.HarnSense.App")
	if !ok {
		if !startMinimized {
			winutil.FocusExistingWindow(ui.WindowTitle)
		}
		return
	}
	defer func() { _ = mutex }()

	_ = ui.Run(cfg, openCalibrate, startMinimized)
}
