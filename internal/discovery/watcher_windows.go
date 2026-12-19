//go:build windows

package discovery

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const (
	maxWaitObjects   = 64
	maxWatchedDirs   = maxWaitObjects - 1 // reserve slot 0 for stop event
	watcherDebounce  = 600 * time.Millisecond
	watchNotifyFlags = windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME
)

func StartWatcher(dirs []string, stop <-chan struct{}, onChange func()) {
	if onChange == nil {
		return
	}
	unique := collectWatchDirs(dirs)
	if len(unique) == 0 {
		return
	}

	go runWatcher(unique, stop, onChange)
}

func collectWatchDirs(extraDirs []string) []string {
	candidates := make([]string, 0, len(HarnessDefs)+len(extraDirs))
	for _, def := range HarnessDefs {
		candidates = append(candidates, filepath.Dir(HarnessPath(def)))
	}
	candidates = append(candidates, extraDirs...)

	seen := make(map[string]bool, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, raw := range candidates {
		if len(out) >= maxWatchedDirs {
			break
		}
		d := strings.TrimSpace(raw)
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		canon := abs
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			canon = real
		}
		st, err := os.Stat(canon)
		if err != nil || !st.IsDir() {
			continue
		}
		key := strings.ToLower(canon)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, canon)
	}
	return out
}

func runWatcher(dirs []string, stop <-chan struct{}, onChange func()) {
	dirHandles := make([]windows.Handle, 0, len(dirs))
	for _, dir := range dirs {
		h, err := windows.FindFirstChangeNotification(dir, false, watchNotifyFlags)
		if err != nil || h == windows.InvalidHandle {
			continue
		}
		dirHandles = append(dirHandles, h)
	}
	if len(dirHandles) == 0 {
		return
	}

	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		for _, h := range dirHandles {
			_ = windows.FindCloseChangeNotification(h)
		}
		return
	}

	handles := make([]windows.Handle, 0, 1+len(dirHandles))
	handles = append(handles, stopEvent)
	handles = append(handles, dirHandles...)

	done := make(chan struct{})
	signalDone := make(chan struct{})
	go func() {
		defer close(signalDone)
		select {
		case <-stop:
			_ = windows.SetEvent(stopEvent)
		case <-done:
		}
	}()

	defer func() {
		close(done)
		<-signalDone
		for _, h := range handles[1:] {
			_ = windows.FindCloseChangeNotification(h)
		}
		_ = windows.CloseHandle(stopEvent)
	}()

	debounceActive := false
	var deadline time.Time

	for len(handles) > 1 {
		select {
		case <-stop:
			return
		default:
		}

		waitMs := uint32(windows.INFINITE)
		if debounceActive {
			rem := time.Until(deadline)
			if rem <= 0 {
				debounceActive = false
				onChange()
				continue
			}
			ms := rem.Milliseconds()
			if ms < 1 {
				ms = 1
			}
			waitMs = uint32(ms)
		}

		event, err := windows.WaitForMultipleObjects(handles, false, waitMs)
		if event == uint32(windows.WAIT_TIMEOUT) || err == windows.WAIT_TIMEOUT {
			if debounceActive {
				debounceActive = false
				select {
				case <-stop:
					return
				default:
					onChange()
				}
			}
			continue
		}
		if event == windows.WAIT_FAILED || err != nil {
			return
		}
		if event >= windows.WAIT_OBJECT_0 && int(event-windows.WAIT_OBJECT_0) < len(handles) {
			idx := int(event - windows.WAIT_OBJECT_0)
			if idx == 0 {
				return
			}
			if nerr := windows.FindNextChangeNotification(handles[idx]); nerr != nil {
				_ = windows.FindCloseChangeNotification(handles[idx])
				handles = append(handles[:idx], handles[idx+1:]...)
			}
			debounceActive = true
			deadline = time.Now().Add(watcherDebounce)
			continue
		}
		return
	}
}
