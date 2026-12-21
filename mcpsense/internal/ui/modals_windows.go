//go:build windows

package ui

import (
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/discovery"
	"github.com/lustresense/mcpsense/internal/gdi"
	"github.com/lustresense/mcpsense/internal/winutil"
)

type modalField struct {
	key    string
	label  string
	val    string
	hwnd   uintptr
	rect   gdi.WinRect
	shown  bool
	mono   bool
	multi  bool
	ctlID  uintptr
	errStr string
}

func (a *App) clearModalFields() {
	for _, f := range a.modalFields {
		if f.hwnd != 0 {
			_, _, _ = procDestroyWindow.Call(f.hwnd)
		}
	}
	a.modalFields = nil
	a.modalScrollY = 0
	a.modalMaxScroll = 0
}

func (a *App) addField(key, label, val string, mono, multi bool) {
	id := uintptr(200 + len(a.modalFields))
	style := uintptr(wsChild | esLeft | esAutoHScroll)
	if multi {
		style = uintptr(wsChild | esLeft | esMultiLine | esAutoVScroll | esWantReturn)
	}
	editCls, _ := syscall.UTF16PtrFromString("EDIT")
	txt, _ := syscall.UTF16PtrFromString(val)
	hInst, _, _ := procGetModuleHandleW.Call(0)
	eh, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(editCls)),
		uintptr(unsafe.Pointer(txt)),
		style,
		0, 0, 10, 10,
		a.hwnd, id, hInst, 0,
	)
	if eh != 0 {
		const gwlpWndProc = ^uintptr(3)
		origWP, _, _ := procGetWindowLongPtrW.Call(eh, gwlpWndProc)
		if origWP != 0 && a.origModalEditWP == 0 {
			a.origModalEditWP = origWP
		}
		if a.modalEditCB == 0 {
			a.modalEditCB = syscall.NewCallback(modalEditSubclassProc)
		}
		_, _, _ = procSetWindowLongPtrW.Call(eh, gwlpWndProc, a.modalEditCB)
	}
	a.modalFields = append(a.modalFields, &modalField{
		key:   key,
		label: label,
		val:   val,
		hwnd:  eh,
		mono:  mono,
		multi: multi,
		ctlID: id,
	})
}

func modalEditSubclassProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := globalApp
	if a != nil && message == wmKeyDown && wParam == vkEscape {
		a.closeModal()
		a.invalidate()
		return 0
	}
	if a != nil && a.origModalEditWP != 0 {
		r, _, _ := procCallWindowProcW.Call(a.origModalEditWP, hwnd, uintptr(message), wParam, lParam)
		return r
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (a *App) fieldValue(key string) string {
	for _, f := range a.modalFields {
		if f.key == key {
			if f.hwnd != 0 {
				return readWinText(f.hwnd)
			}
			return f.val
		}
	}
	return ""
}

func (a *App) isModalEditHWND(h uintptr) bool {
	for _, f := range a.modalFields {
		if f.hwnd == h && h != 0 {
			return true
		}
	}
	return false
}

func readWinText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return syscall.UTF16ToString(buf)
}

func (a *App) closeModal() {
	a.clearModalFields()
	a.modalKind = modalNone
	a.modalMCPID = ""
	a.diffRows = nil
}

func (a *App) openModal(kind modalKind, mcpID string) {
	a.clearModalFields()
	a.modalKind = kind
	a.modalMCPID = mcpID
	if a.searchHWND != 0 && a.searchShown {
		_, _, _ = procShowWindow.Call(a.searchHWND, swHide)
		a.searchShown = false
	}

	snap := a.Snapshot()
	switch kind {
	case modalConfig:
		for _, m := range snap.Owned {
			if m.ID != mcpID {
				continue
			}
			if m.ID == "figcraft-gatekeeper" {
				a.cfgMode = m.ApprovalMode
				if a.cfgMode == "" {
					a.cfgMode = "per_chat"
				}
				a.cfgHeadless = strings.EqualFold(m.Env["FIGCRAFT_HEADLESS"], "true")
				a.cfgAutoRestart = m.AutoRestart
				for _, k := range []string{
					"PUBLIC_URL",
					"GATEKEEPER_PORT",
					"ADMIN_PORT",
					"FIGCRAFT_CLI_PATH",
					"FIGCRAFT_ROOT",
					"SESSION_TTL_MINUTES",
					"IDLE_LOCK_MINUTES",
					"APPROVAL_TIMEOUT_SECONDS",
					"RATE_LIMIT_PER_MIN",
					"OAUTH_TOKEN_TTL_SECONDS",
					"ALLOWED_ORIGINS",
				} {
					a.addField(k, k, m.Env[k], true, false)
				}
			} else if m.ID == "harn" {
				a.cfgHarnEager = m.EagerMode
				a.cfgAutoRestart = m.AutoRestart
				a.addField("DATA_DIR", "Data Dir", m.DataDir, true, false)
			} else {
				a.cfgAutoRestart = m.AutoRestart
			}
		}

	case modalRegister:
		a.regHarnesses = map[string]bool{"agy-cli": true, "antigravity-ide": true}
		a.regAutoStart = false
		a.regAutoRestart = false
		a.addField("id", "MCP ID", a.regPrefillID, true, false)
		a.addField("name", "Display Name", a.regPrefillName, false, false)
		a.addField("command", "Command / Exe Path", a.regPrefillCmd, true, false)
		a.addField("args", "Args (space-separated)", strings.Join(a.regPrefillArgs, " "), true, false)
		a.addField("cwd", "Working Dir (optional)", a.regPrefillCwd, true, false)
		a.addField("health_url", "Health URL (optional)", "", true, false)
		a.regPrefillID, a.regPrefillName, a.regPrefillCmd, a.regPrefillArgs, a.regPrefillCwd = "", "", "", nil, ""

	case modalExtEdit:
		ext := a.findExt(snap, mcpID)
		if ext == nil {
			a.closeModal()
			return
		}
		var envLines []string
		for k, v := range ext.NonSecretEnv {
			envLines = append(envLines, k+"="+v)
		}
		a.addField("alias", "Display Alias", ext.Alias, false, false)
		a.addField("category", "Category", ext.Category, false, false)
		a.addField("note", "Risk / Note", ext.Note, false, false)
		a.addField("args", "Args (space-separated)", strings.Join(ext.Args, " "), true, false)
		a.addField("env", "Non-Secret Env (KEY=VAL lines)", strings.Join(envLines, "\r\n"), true, true)

	case modalDiff:
		a.diffRows = a.be.GetExternalDiff(mcpID)

	case modalWrap:
		ext := a.findExt(snap, mcpID)
		if ext == nil {
			a.closeModal()
			return
		}
		up := ext.Target
		port := "7810"
		tHost, tPath := "", "^/mcp$"
		for _, r := range snap.WrapRules {
			if r.ID == mcpID {
				up = r.UpstreamURL
				port = strconv.Itoa(int(r.ListenPort))
				tHost = r.TunnelHostname
				if r.TunnelPath != "" {
					tPath = r.TunnelPath
				}
				break
			}
		}
		a.addField("upstream", "Upstream URL", up, true, false)
		a.addField("port", "Loopback Listen Port (127.0.0.1)", port, true, false)
		a.addField("tunnel_host", "Tunnel Hostname (optional)", tHost, true, false)
		a.addField("tunnel_path", "Tunnel Path Regex (path-locked)", tPath, true, false)

	case modalTunnelRule:
		a.addField("host", "Hostname (e.g. mcp2.example.com)", "", true, false)
		a.addField("path", "Path Regex (e.g. ^/(mcp|token)$)", "^/mcp$", true, false)
		a.addField("service", "Loopback Service (e.g. http://127.0.0.1:7810)", "http://127.0.0.1:", true, false)
	}
}

func (a *App) handleModalClick(id string, refresh func()) bool {
	snap := a.Snapshot()
	switch {
	case id == "modal:close":
		a.closeModal()
		return true
	case id == "cal:matrix":
		a.closeModal()
		a.view = viewMatrix
		a.scrollY = 0
		return true
	case id == "cal:rescan":
		a.runAsync(func() (string, gdi.Color) {
			s, rep := a.be.RunCalibration()
			a.SetSnapshot(s)
			if a.refreshFn != nil {
				a.refreshFn()
			}
			return fmt.Sprintf("Re-scanned: %d OK · %d warn · %d err", rep.OKCount, rep.WarnCount, rep.ErrCount), colOK
		}, nil)
		return true
	case id == "modal:open_matrix":
		a.closeModal()
		a.view = viewMatrix
		a.scrollY = 0
		return true
	case id == "modal:open_uninstall":
		mid := a.modalMCPID
		a.delFolder = false
		a.openModal(modalUninstall, mid)
		return true
	case id == "modal:open_ext_edit":
		a.openModal(modalExtEdit, a.modalMCPID)
		return true
	case id == "modal:open_diff":
		a.openModal(modalDiff, a.modalMCPID)
		return true
	case id == "modal:open_wrap":
		a.openModal(modalWrap, a.modalMCPID)
		return true
	case id == "modal:toggle_del":
		a.delFolder = !a.delFolder
		return true
	case id == "modal:confirm_uninstall":
		mid, del := a.modalMCPID, a.delFolder
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			n, _, err := a.be.UninstallMCP(mid, del)
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Uninstalled %s (%d client)", mid, n), colWarn
		}, refresh)
		return true
	case id == "modal:promote":
		ext := a.findExt(snap, a.modalMCPID)
		if ext == nil {
			return true
		}
		cp := *ext
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.PromoteExternalToOwned(cp); err != nil {
				return err.Error(), colDanger
			}
			return "Promoted " + cp.Name + " to Owned", colOK
		}, refresh)
		return true
	case id == "modal:toggle_hide":
		ext := a.findExt(snap, a.modalMCPID)
		if ext == nil {
			return true
		}
		want := !ext.Hidden
		eid := ext.ID
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SetExternalHidden(eid, want); err != nil {
				return err.Error(), colDanger
			}
			if want {
				return eid + " hidden", colWarn
			}
			return eid + " visible", colOK
		}, refresh)
		return true
	case strings.HasPrefix(id, "cfg:mode:"):
		a.cfgMode = strings.TrimPrefix(id, "cfg:mode:")
		return true
	case id == "cfg:toggle_headless":
		a.cfgHeadless = !a.cfgHeadless
		return true
	case id == "cfg:toggle_autorestart":
		a.cfgAutoRestart = !a.cfgAutoRestart
		return true
	case id == "cfg:toggle_harn_eager":
		a.cfgHarnEager = !a.cfgHarnEager
		return true
	case id == "cfg:save_figcraft":
		updates := map[string]string{
			"APPROVAL_MODE":     a.cfgMode,
			"FIGCRAFT_HEADLESS": strconv.FormatBool(a.cfgHeadless),
		}
		for _, f := range a.modalFields {
			updates[f.key] = strings.TrimSpace(readWinText(f.hwnd))
		}
		wantAuto := a.cfgAutoRestart
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SaveFigcraftEnv(updates); err != nil {
				return err.Error(), colDanger
			}
			if a.be.Config().Figcraft.AutoRestart != wantAuto {
				_, _ = a.be.ToggleAutoRestart("figcraft-gatekeeper")
			}
			return "Saved gatekeeper.env & restarted", colOK
		}, refresh)
		return true
	case id == "cfg:save_harn":
		dataDir := strings.TrimSpace(a.fieldValue("DATA_DIR"))
		eager := a.cfgHarnEager
		auto := a.cfgAutoRestart
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SaveHarnConfig(dataDir, eager, auto); err != nil {
				return err.Error(), colDanger
			}
			return "Saved HARN config", colOK
		}, refresh)
		return true
	case id == "cfg:save_custom_ar":
		mid := a.modalMCPID
		a.runAsync(func() (string, gdi.Color) {
			v, err := a.be.ToggleAutoRestart(mid)
			if err != nil {
				return err.Error(), colDanger
			}
			a.cfgAutoRestart = v
			return fmt.Sprintf("Auto-restart: %v", v), colOK
		}, refresh)
		return true
	case id == "cfg:remove_custom":
		mid := a.modalMCPID
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.RemoveCustomOwned(mid, false); err != nil {
				return err.Error(), colDanger
			}
			return "Demoted " + mid + " (harness JSONs kept)", colWarn
		}, refresh)
		return true
	case id == "hub:toggle_focus":
		a.be.ToggleAutoFocusPin()
		refresh()
		return true
	case id == "hub:toggle_mute":
		muted := a.be.ToggleSoundMuted()
		if muted {
			a.Toast("Sound muted", colWarn)
		} else {
			a.Toast("Sound ON", colOK)
		}
		refresh()
		return true
	case id == "hub:toggle_autostart":
		want := !snap.Autostart
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SetAutostart(want); err != nil {
				return err.Error(), colDanger
			}
			if want {
				return "Autostart enabled (HKCU Run)", colOK
			}
			return "Autostart disabled", colWarn
		}, refresh)
		return true
	case strings.HasPrefix(id, "reg:h:"):
		hid := strings.TrimPrefix(id, "reg:h:")
		if a.regHarnesses == nil {
			a.regHarnesses = map[string]bool{}
		}
		a.regHarnesses[hid] = !a.regHarnesses[hid]
		return true
	case id == "reg:toggle_autostart":
		a.regAutoStart = !a.regAutoStart
		return true
	case id == "reg:toggle_autorestart":
		a.regAutoRestart = !a.regAutoRestart
		return true
	case id == "reg:submit":
		spec := config.CustomOwnedMCP{
			ID:          strings.TrimSpace(a.fieldValue("id")),
			Name:        strings.TrimSpace(a.fieldValue("name")),
			Command:     strings.TrimSpace(a.fieldValue("command")),
			Args:        strings.Fields(a.fieldValue("args")),
			Cwd:         strings.TrimSpace(a.fieldValue("cwd")),
			HealthURL:   strings.TrimSpace(a.fieldValue("health_url")),
			AutoStart:   a.regAutoStart,
			AutoRestart: a.regAutoRestart,
		}
		var hs []string
		for _, hd := range discovery.HarnessDefs {
			if a.regHarnesses[hd.ID] {
				hs = append(hs, hd.ID)
			}
		}
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.RegisterCustomOwned(spec, hs); err != nil {
				return err.Error(), colDanger
			}
			return "Registered " + spec.ID, colOK
		}, refresh)
		return true
	case id == "extedit:save":
		eid := a.modalMCPID
		alias := strings.TrimSpace(a.fieldValue("alias"))
		cat := strings.TrimSpace(a.fieldValue("category"))
		note := strings.TrimSpace(a.fieldValue("note"))
		args := strings.Fields(a.fieldValue("args"))
		envRaw := a.fieldValue("env")
		nonSec := map[string]string{}
		for _, line := range strings.Split(strings.ReplaceAll(envRaw, "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			if k, v, ok := strings.Cut(t, "="); ok {
				nonSec[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.SetExternalMeta(eid, config.ExternalMeta{Alias: alias, Category: cat, Note: note}); err != nil {
				return err.Error(), colDanger
			}
			if err := a.be.UpdateExternalArgsEnv(eid, "", args, nonSec); err != nil {
				return err.Error(), colDanger
			}
			return "Saved " + eid + " args/env (.bak)", colOK
		}, refresh)
		return true
	case strings.HasPrefix(id, "diff:sync:"):
		src := strings.TrimPrefix(id, "diff:sync:")
		eid := a.modalMCPID
		a.runAsync(func() (string, gdi.Color) {
			n, err := a.be.SyncExternalFrom(eid, src)
			if err != nil {
				return err.Error(), colDanger
			}
			a.diffRows = a.be.GetExternalDiff(eid)
			return fmt.Sprintf("Synced %d client(s) from %s", n, src), colOK
		}, refresh)
		return true
	case id == "wrap:enable":
		eid := a.modalMCPID
		up := strings.TrimSpace(a.fieldValue("upstream"))
		pNum, _ := strconv.Atoi(strings.TrimSpace(a.fieldValue("port")))
		th := strings.TrimSpace(a.fieldValue("tunnel_host"))
		tp := strings.TrimSpace(a.fieldValue("tunnel_path"))
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if pNum < 1 || pNum > 65535 {
				return "Invalid port (1-65535)", colDanger
			}
			rule := config.WrapRule{
				ID:             eid,
				UpstreamURL:    up,
				ListenPort:     uint16(pNum),
				TunnelHostname: th,
				TunnelPath:     tp,
				Enabled:        true,
			}
			if err := a.be.EnableWrapRule(rule); err != nil {
				return err.Error(), colDanger
			}
			if th != "" && tp != "" {
				svc := fmt.Sprintf("http://127.0.0.1:%d", pNum)
				if err := a.be.AppendTunnelRule(th, tp, svc); err != nil {
					return "Wrapped (tunnel skipped: " + err.Error() + ")", colWarn
				}
			}
			return fmt.Sprintf("Wrapped %s on 127.0.0.1:%d", eid, pNum), colOK
		}, refresh)
		return true
	case id == "wrap:disable":
		eid := a.modalMCPID
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.DisableWrapRule(eid); err != nil {
				return err.Error(), colDanger
			}
			return "Disabled wrap proxy for " + eid, colWarn
		}, refresh)
		return true
	case id == "tunrule:save":
		host := strings.TrimSpace(a.fieldValue("host"))
		path := strings.TrimSpace(a.fieldValue("path"))
		svc := strings.TrimSpace(a.fieldValue("service"))
		a.closeModal()
		a.runAsync(func() (string, gdi.Color) {
			if err := a.be.AppendTunnelRule(host, path, svc); err != nil {
				return err.Error(), colDanger
			}
			return "Added tunnel rule (.bak saved)", colOK
		}, refresh)
		return true
	}
	return false
}

func (a *App) drawModal(w, h int32, snap backend.LiveSnapshot) {
	s := a.surf
	s.FillRect(0, 0, w, h, colOverlayBg)

	mw := w - a.dp(36)
	pad := a.dp(15)
	mx := (w - mw) / 2
	maxMH := h - a.dp(56)
	// Hide all modal EDIT controls first; only re-show ones currently inside clip bounds
	for _, f := range a.modalFields {
		f.shown = false
	}

	var title, titleBtn string
	titleCol := colTextPri
	var drawBody func(bx, by, bw int32) int32
	var drawFooter func(fx, fy, fw int32)
	footH := a.dp(42)

	switch a.modalKind {
	case modalInspect:
		ext := a.findExt(snap, a.modalMCPID)
		if ext == nil {
			a.closeModal()
			return
		}
		title, titleBtn = ext.Name, "Esc"
		footH = a.dp(74)
		drawBody = func(bx, by, bw int32) int32 {
			meta := fmt.Sprintf("Transport: %s   ·   Health: %s", ext.Transport, ext.Health)
			if ext.Category != "" {
				meta += "   ·   " + ext.Category
			}
			s.DrawText(meta, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontSans, a.sp(11), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			by += a.dp(22)
			_, th := s.MeasureText(ext.Target, fontMono, a.sp(10), fwNorm, bw-a.dp(16), gdi.DTWordBreak|gdi.DTEditControl)
			boxH := th + a.dp(14)
			s.FillBorderedRoundRect(bx, by, bw, boxH, a.dp(8), colInset, colBorder)
			s.DrawText(ext.Target, gdi.WinRect{Left: bx + a.dp(8), Top: by + a.dp(7), Right: bx + bw - a.dp(8), Bottom: by + boxH - a.dp(7)}, fontMono, a.sp(10), fwNorm, colAccent, gdi.DTLeft|gdi.DTWordBreak|gdi.DTEditControl)
			by += boxH + a.dp(8)
			secTxt := "Secrets: None detected"
			if len(ext.SecretEnvKeys) > 0 {
				secTxt = "Protected secrets (masked): " + strings.Join(ext.SecretEnvKeys, ", ")
			} else if ext.HasSecretEnv {
				secTxt = "Secrets: •••••• (masked)"
			}
			s.DrawText(secTxt, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontSans, a.sp(10), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			by += a.dp(20)
			if ext.Note != "" {
				s.DrawText("Note: "+ext.Note, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontSans, a.sp(10.5), fwNorm, colWarn, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				by += a.dp(20)
			}
			return by
		}
		drawFooter = func(fx, fy, fw int32) {
			r1 := fy + a.dp(16)
			x := a.drawBtnLeft(fx, r1, "modal:open_ext_edit", "Edit Args/Env", colTextPri, colCardElev, colBorder, false) + a.dp(5)
			x = a.drawBtnLeft(x, r1, "modal:open_diff", "Diff", colTextPri, colCardElev, colBorder, false) + a.dp(5)
			if ext.Transport == "http" {
				x = a.drawBtnLeft(x, r1, "modal:open_wrap", "Wrap Proxy", colOK, colOKBg, colOKBdr, false) + a.dp(5)
			}
			a.drawBtnLeft(x, r1, "modal:promote", "Promote Owned", colAccent, colCardElev, colBorder, false)

			r2 := fy + a.dp(48)
			hideLbl := "Hide"
			if ext.Hidden {
				hideLbl = "Unhide"
			}
			lx := a.drawBtnLeft(fx, r2, "modal:open_uninstall", "Uninstall MCP", colDanger, colDangerBg, colDangerBdr, false) + a.dp(5)
			a.drawBtnLeft(lx, r2, "modal:toggle_hide", hideLbl, colTextSec, colNone, colNone, false)
			rx := a.drawBtnRight(fx+fw, r2, "modal:open_matrix", "Matrix", colOK, colOKBg, colOKBdr, false)
			a.drawBtnRight(rx-a.dp(5), r2, "modal:close", "Close", colTextSec, colNone, colNone, false)
		}

	case modalUninstall:
		ext := a.findExt(snap, a.modalMCPID)
		if ext == nil {
			a.closeModal()
			return
		}
		title, titleCol = "Uninstall "+ext.Name+"?", colDanger
		drawBody = func(bx, by, bw int32) int32 {
			s.FillBorderedRoundRect(bx, by, bw, a.dp(42), a.dp(8), colWarnBg, colWarnBdr)
			s.DrawText("Removes "+ext.ID+" from all AI client JSON configs (.bak & Undo saved first).", gdi.WinRect{Left: bx + a.dp(9), Top: by + a.dp(6), Right: bx + bw - a.dp(9), Bottom: by + a.dp(38)}, fontSans, a.sp(10.5), fwNorm, colWarn, gdi.DTLeft|gdi.DTWordBreak)
			by += a.dp(52)
			if ext.RemovableDir == "" {
				s.DrawText("Target is outside watch folders — config entries only.", gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(22)}, fontSans, a.sp(10.5), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine)
				return by + a.dp(26)
			}
			cbSz := a.dp(16)
			cbBg, cbBdr := colInset, colBorderStr
			if a.delFolder {
				cbBg, cbBdr = colDanger, colDanger
			}
			s.FillBorderedRoundRect(bx, by, cbSz, cbSz, a.dp(4), cbBg, cbBdr)
			if a.delFolder {
				s.DrawText("✓", gdi.WinRect{Left: bx, Top: by, Right: bx + cbSz, Bottom: by + cbSz}, fontSans, a.sp(11), fwBold, colShell, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
			}
			s.DrawText("Also delete "+ext.RemovableDir, gdi.WinRect{Left: bx + cbSz + a.dp(8), Top: by - a.dp(2), Right: bx + bw, Bottom: by + cbSz + a.dp(2)}, fontSans, a.sp(10.5), fwNorm, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
			a.addHit("modal:toggle_del", gdi.WinRect{Left: bx, Top: by - a.dp(4), Right: bx + bw, Bottom: by + cbSz + a.dp(4)}, false)
			return by + a.dp(26)
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			rx := a.drawBtnRight(fx+fw, cy, "modal:confirm_uninstall", "Uninstall", colDanger, colDangerBg, colDangerBdr, false)
			a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
		}

	case modalConfig:
		var target *backend.OwnedMCP
		for i := range snap.Owned {
			if snap.Owned[i].ID == a.modalMCPID {
				target = &snap.Owned[i]
			}
		}
		if target == nil {
			a.closeModal()
			return
		}
		title, titleBtn = target.Name+" Config", "Esc"
		if target.ID == "figcraft-gatekeeper" {
			drawBody = func(bx, by, bw int32) int32 {
				s.DrawText("APPROVAL_MODE", gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(16)}, fontSans, a.sp(10), fwSemi, colTextSec, gdi.DTLeft|gdi.DTSingleLine)
				by += a.dp(20)
				cx := bx
				for _, m := range []string{"per_chat", "oauth_once", "write_guard"} {
					fg, bg, bdr := colTextSec, colNone, colBorder
					if a.cfgMode == m {
						fg, bg, bdr = colOK, colOKBg, colOKBdr
					}
					cx = a.drawBtnLeft(cx, by+a.dp(12), "cfg:mode:"+m, m, fg, bg, bdr, false) + a.dp(5)
				}
				by += a.dp(32)
				by = a.drawToggleRow(bx, by, bw, "FIGCRAFT_HEADLESS (no GUI window)", "cfg:toggle_headless", a.cfgHeadless)
				by = a.drawToggleRow(bx, by, bw, "Auto-restart on crash (max 3 / 5m)", "cfg:toggle_autorestart", a.cfgAutoRestart)
				by += a.dp(4)
				return a.drawModalFields(bx, by, bw)
			}
			drawFooter = func(fx, fy, fw int32) {
				cy := fy + footH/2
				rx := a.drawBtnRight(fx+fw, cy, "cfg:save_figcraft", "Save & Restart", colOK, colOKBg, colOKBdr, false)
				a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
			}
		} else if target.ID == "harn" {
			drawBody = func(bx, by, bw int32) int32 {
				s.DrawText("DB: "+target.DBPath, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontMono, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				by += a.dp(24)
				by = a.drawToggleRow(bx, by, bw, "eager mode (agy-cli mcp_config.json)", "cfg:toggle_harn_eager", a.cfgHarnEager)
				by = a.drawToggleRow(bx, by, bw, "Auto-restart companion on crash", "cfg:toggle_autorestart", a.cfgAutoRestart)
				by += a.dp(4)
				return a.drawModalFields(bx, by, bw)
			}
			drawFooter = func(fx, fy, fw int32) {
				cy := fy + footH/2
				rx := a.drawBtnRight(fx+fw, cy, "cfg:save_harn", "Save", colOK, colOKBg, colOKBdr, false)
				a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
			}
		} else {
			drawBody = func(bx, by, bw int32) int32 {
				s.DrawText("Command: "+target.Command, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontMono, a.sp(10), fwNorm, colAccent, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				by += a.dp(20)
				if target.Cwd != "" {
					s.DrawText("CWD: "+target.Cwd, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(18)}, fontMono, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
					by += a.dp(20)
				}
				return a.drawToggleRow(bx, by, bw, "Auto-restart on crash (max 3 / 5m)", "cfg:save_custom_ar", a.cfgAutoRestart)
			}
			drawFooter = func(fx, fy, fw int32) {
				cy := fy + footH/2
				a.drawBtnLeft(fx, cy, "cfg:remove_custom", "Demote / Unregister", colDanger, colDangerBg, colDangerBdr, false)
				a.drawBtnRight(fx+fw, cy, "modal:close", "Close", colTextSec, colNone, colNone, false)
			}
		}

	case modalHub:
		title, titleBtn = "MCPSense Settings", "Esc"
		footH = a.dp(14)
		drawBody = func(bx, by, bw int32) int32 {
			by = a.drawToggleRow(bx, by, bw, "Auto-focus popup on PIN", "hub:toggle_focus", snap.AutoFocusPin)
			by = a.drawToggleRow(bx, by, bw, "Mute PIN chime", "hub:toggle_mute", snap.SoundMuted)
			by = a.drawToggleRow(bx, by, bw, "Launch on Windows logon (HKCU Run)", "hub:toggle_autostart", snap.Autostart)
			by += a.dp(6)
			wfTxt := "Watch folders: " + strings.Join(a.be.Config().WatchFolders, ", ")
			_, wfh := s.MeasureText(wfTxt, fontSans, a.sp(10), fwNorm, bw, gdi.DTWordBreak)
			s.DrawText(wfTxt, gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + wfh + a.dp(4)}, fontSans, a.sp(10), fwNorm, colTextMuted, gdi.DTLeft|gdi.DTWordBreak)
			return by + wfh + a.dp(8)
		}

	case modalRegister:
		title, titleBtn = "Register Local MCP", "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			by = a.drawModalFields(bx, by, bw)
			s.DrawText("Register in harnesses:", gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(16)}, fontSans, a.sp(10), fwSemi, colTextSec, gdi.DTLeft|gdi.DTSingleLine)
			by += a.dp(20)
			cx := bx
			for _, hd := range discovery.HarnessDefs {
				on := a.regHarnesses[hd.ID]
				fg, bg, bdr := colTextSec, colNone, colBorder
				if on {
					fg, bg, bdr = colOK, colOKBg, colOKBdr
				}
				cx = a.drawBtnLeft(cx, by+a.dp(12), "reg:h:"+hd.ID, hd.Short, fg, bg, bdr, false) + a.dp(5)
			}
			by += a.dp(32)
			by = a.drawToggleRow(bx, by, bw, "Auto-start with MCPSense daemon", "reg:toggle_autostart", a.regAutoStart)
			return a.drawToggleRow(bx, by, bw, "Auto-restart on crash", "reg:toggle_autorestart", a.regAutoRestart)
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			rx := a.drawBtnRight(fx+fw, cy, "reg:submit", "Register & Save", colOK, colOKBg, colOKBdr, false)
			a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
		}

	case modalExtEdit:
		ext := a.findExt(snap, a.modalMCPID)
		if ext == nil {
			a.closeModal()
			return
		}
		title, titleBtn = "Edit "+ext.Name, "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			if len(ext.SecretEnvKeys) > 0 {
				s.FillBorderedRoundRect(bx, by, bw, a.dp(30), a.dp(7), colWarnBg, colWarnBdr)
				s.DrawText("Protected secrets kept untouched: "+strings.Join(ext.SecretEnvKeys, ", "), gdi.WinRect{Left: bx + a.dp(8), Top: by, Right: bx + bw - a.dp(8), Bottom: by + a.dp(30)}, fontSans, a.sp(9.5), fwNorm, colWarn, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
				by += a.dp(38)
			}
			return a.drawModalFields(bx, by, bw)
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			rx := a.drawBtnRight(fx+fw, cy, "extedit:save", "Save (.bak)", colOK, colOKBg, colOKBdr, false)
			a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
		}

	case modalDiff:
		title, titleBtn = "Harness Diff: "+a.modalMCPID, "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			for _, row := range a.diffRows {
				bg, bdr := colCard, colBorder
				if row.Differs {
					bg, bdr = gdi.RGB(0x1E1B12), colWarnBdr
				}
				rh := a.dp(46)
				s.FillBorderedRoundRect(bx, by, bw, rh, a.dp(8), bg, bdr)
				st := "Not set"
				sc := colTextMuted
				if row.Present && row.Enabled {
					st, sc = "ON", colOK
				} else if row.Present {
					st, sc = "OFF", colWarn
				}
				s.DrawText(row.Short+" · "+st, gdi.WinRect{Left: bx + a.dp(10), Top: by + a.dp(6), Right: bx + bw - a.dp(110), Bottom: by + a.dp(22)}, fontSans, a.sp(11), fwSemi, sc, gdi.DTLeft|gdi.DTSingleLine)
				detail := strings.TrimSpace(row.Target + " " + strings.Join(row.Args, " "))
				if detail == "" {
					detail = "(absent)"
				}
				s.DrawText(detail, gdi.WinRect{Left: bx + a.dp(10), Top: by + a.dp(23), Right: bx + bw - a.dp(110), Bottom: by + a.dp(40)}, fontMono, a.sp(9.5), fwNorm, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				if row.Present {
					a.drawBtnRight(bx+bw-a.dp(8), by+rh/2, "diff:sync:"+row.HarnessID, "Sync All", colOK, colOKBg, colOKBdr, false)
				}
				by += rh + a.dp(6)
			}
			return by
		}
		drawFooter = func(fx, fy, fw int32) {
			a.drawBtnRight(fx+fw, fy+footH/2, "modal:close", "Close", colTextSec, colNone, colNone, false)
		}

	case modalWrap:
		title, titleBtn = "Wrap HTTP MCP: "+a.modalMCPID, "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			s.DrawText("Runs a loopback-only PIN proxy on 127.0.0.1 (requires 4-digit PIN approval before forwarding).", gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(32)}, fontSans, a.sp(10), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak)
			return a.drawModalFields(bx, by+a.dp(36), bw)
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			a.drawBtnLeft(fx, cy, "wrap:disable", "Disable", colDanger, colDangerBg, colDangerBdr, false)
			rx := a.drawBtnRight(fx+fw, cy, "wrap:enable", "Enable Wrap", colOK, colOKBg, colOKBdr, false)
			a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
		}

	case modalTunnelRule:
		title, titleBtn = "Add Path-Locked Ingress Rule", "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			s.DrawText("Admin/hub ports and wildcard paths (/*, .*) are blocked automatically.", gdi.WinRect{Left: bx, Top: by, Right: bx + bw, Bottom: by + a.dp(20)}, fontSans, a.sp(10), fwNorm, colWarn, gdi.DTLeft|gdi.DTSingleLine)
			return a.drawModalFields(bx, by+a.dp(24), bw)
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			rx := a.drawBtnRight(fx+fw, cy, "tunrule:save", "Save Rule", colOK, colOKBg, colOKBdr, false)
			a.drawBtnRight(rx-a.dp(6), cy, "modal:close", "Cancel", colTextSec, colNone, colNone, false)
		}

	case modalCalibrate:
		rep := snap.Calibration.Report
		title, titleBtn = "System Calibration Report", "Esc"
		drawBody = func(bx, by, bw int32) int32 {
			// Summary banner
			sumBg, sumBdr, sumCol := colOKBg, colOKBdr, colOK
			if rep.ErrCount > 0 {
				sumBg, sumBdr, sumCol = colDangerBg, colDangerBdr, colDanger
			} else if rep.WarnCount > 0 {
				sumBg, sumBdr, sumCol = colWarnBg, colWarnBdr, colWarn
			}
			sh := a.dp(34)
			s.FillBorderedRoundRect(bx, by, bw, sh, a.dp(8), sumBg, sumBdr)
			sumTxt := fmt.Sprintf("%d OK  ·  %d Warning(s)  ·  %d Issue(s)  ·  HARN %d/%d clients", rep.OKCount, rep.WarnCount, rep.ErrCount, rep.HarnConnected, rep.HarnInstalledClients)
			s.DrawText(sumTxt, gdi.WinRect{Left: bx + a.dp(10), Top: by, Right: bx + bw - a.dp(10), Bottom: by + sh}, fontSans, a.sp(10.5), fwSemi, sumCol, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
			by += sh + a.dp(8)

			for _, ck := range rep.Checks {
				stCol, stBg, stBdr, stLbl := colOK, colOKBg, colOKBdr, "OK"
				if ck.Status == "warn" {
					stCol, stBg, stBdr, stLbl = colWarn, colWarnBg, colWarnBdr, "WARN"
				} else if ck.Status == "err" {
					stCol, stBg, stBdr, stLbl = colDanger, colDangerBg, colDangerBdr, "ERR"
				}
				_, dh := s.MeasureText(ck.Detail, fontSans, a.sp(9.8), fwNorm, bw-a.dp(20), gdi.DTWordBreak)
				rh := a.dp(28) + dh + a.dp(8)
				s.FillBorderedRoundRect(bx, by, bw, rh, a.dp(8), colCard, colBorder)
				s.DrawText(ck.Category+" · "+ck.Label, gdi.WinRect{Left: bx + a.dp(10), Top: by + a.dp(6), Right: bx + bw - a.dp(64), Bottom: by + a.dp(23)}, fontSans, a.sp(10.8), fwSemi, colTextPri, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				a.drawPillRight(bx+bw-a.dp(8), by+a.dp(14), stLbl, stCol, stBg, stBdr)
				s.DrawText(ck.Detail, gdi.WinRect{Left: bx + a.dp(10), Top: by + a.dp(24), Right: bx + bw - a.dp(10), Bottom: by + rh - a.dp(6)}, fontSans, a.sp(9.8), fwNorm, colTextSec, gdi.DTLeft|gdi.DTWordBreak)
				by += rh + a.dp(6)
			}
			return by
		}
		drawFooter = func(fx, fy, fw int32) {
			cy := fy + footH/2
			a.drawBtnLeft(fx, cy, "cal:matrix", "Open Matrix", colOK, colOKBg, colOKBdr, false)
			rx := a.drawBtnRight(fx+fw, cy, "modal:close", "Close", colTextSec, colNone, colNone, false)
			a.drawBtnRight(rx-a.dp(6), cy, "cal:rescan", "Re-Scan", colTextPri, colCardElev, colBorder, false)
		}
	}

	if drawBody == nil {
		return
	}

	// Compute desired modal height (two-pass using offscreen clip or clamped scroll).
	headH := a.dp(44)
	desiredH := a.dp(260)
	switch a.modalKind {
	case modalConfig:
		if a.modalMCPID == "figcraft-gatekeeper" {
			desiredH = maxMH
		} else if a.modalMCPID == "harn" {
			desiredH = a.dp(250)
		} else {
			desiredH = a.dp(205)
		}
	case modalRegister:
		desiredH = maxMH
	case modalExtEdit:
		desiredH = a.dp(430)
	case modalDiff:
		desiredH = a.dp(365)
	case modalWrap:
		desiredH = a.dp(345)
	case modalTunnelRule:
		desiredH = a.dp(275)
	case modalInspect:
		desiredH = a.dp(240)
	case modalUninstall:
		desiredH = a.dp(190)
	case modalHub:
		desiredH = a.dp(215)
	case modalCalibrate:
		desiredH = maxMH
	}
	if desiredH > maxMH {
		desiredH = maxMH
	}
	my := (h - desiredH) / 2
	s.FillBorderedRoundRect(mx, my, mw, desiredH, a.dp(12), gdi.RGB(0x101616), colBorderStr)

	// Header
	s.DrawText(title, gdi.WinRect{Left: mx + pad, Top: my + a.dp(10), Right: mx + mw - a.dp(62), Bottom: my + headH}, fontSans, a.sp(13.5), fwSemi, titleCol, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
	if titleBtn != "" {
		a.drawBtnRight(mx+mw-pad, my+headH/2, "modal:close", titleBtn, colTextSec, colNone, colNone, false)
	}
	s.FillRect(mx+1, my+headH-1, mw-2, 1, colBorder)

	// Clipped scrollable body
	a.modalBodyTop = my + headH + a.dp(6)
	a.modalBodyBottom = my + desiredH - footH
	s.SetClip(gdi.WinRect{Left: mx + 1, Top: a.modalBodyTop, Right: mx + mw - 1, Bottom: a.modalBodyBottom})
	endY := drawBody(mx+pad, a.modalBodyTop+a.dp(4)-a.modalScrollY, mw-pad*2)
	s.ResetClip()

	contentH := (endY + a.modalScrollY) - (a.modalBodyTop + a.dp(4)) + a.dp(10)
	viewH := a.modalBodyBottom - a.modalBodyTop
	if contentH > viewH && viewH > 0 {
		a.modalMaxScroll = contentH - viewH
		if a.modalScrollY > a.modalMaxScroll {
			a.modalScrollY = a.modalMaxScroll
		}
		sbH := viewH * viewH / contentH
		if sbH < a.dp(24) {
			sbH = a.dp(24)
		}
		sbY := a.modalBodyTop + (viewH-sbH)*a.modalScrollY/a.modalMaxScroll
		s.FillRoundRect(mx+mw-a.dp(7), sbY+a.dp(2), a.dp(3), sbH-a.dp(4), a.dp(2), colScroll)
	} else {
		a.modalMaxScroll = 0
		a.modalScrollY = 0
	}

	// Sync modal EDIT controls
	for _, f := range a.modalFields {
		if f.hwnd == 0 {
			continue
		}
		if f.shown && f.rect.Top >= a.modalBodyTop && f.rect.Bottom <= a.modalBodyBottom {
			fam, sz := fontSans, a.sp(11)
			if f.mono {
				fam, sz = fontMono, a.sp(10.2)
			}
			_, _, _ = procSendMessageW.Call(f.hwnd, wmSetFont, s.Font(fam, sz, fwNorm), 1)
			_, _, _ = procMoveWindow.Call(f.hwnd,
				uintptr(f.rect.Left), uintptr(f.rect.Top),
				uintptr(f.rect.Right-f.rect.Left), uintptr(f.rect.Bottom-f.rect.Top), 1)
			_, _, _ = procShowWindow.Call(f.hwnd, swShow)
		} else {
			_, _, _ = procShowWindow.Call(f.hwnd, swHide)
		}
	}

	// Footer
	if drawFooter != nil {
		s.FillRect(mx+1, my+desiredH-footH, mw-2, 1, colBorder)
		drawFooter(mx+pad, my+desiredH-footH, mw-pad*2)
	}
}

func (a *App) drawToggleRow(x, y, w int32, label, btnID string, on bool) int32 {
	rh := a.dp(28)
	a.surf.DrawText(label, gdi.WinRect{Left: x, Top: y, Right: x + w - a.dp(62), Bottom: y + rh}, fontSans, a.sp(11), fwNorm, colTextPri, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
	txt, fg, bg, bdr := "OFF", colTextSec, colCardElev, colBorder
	if on {
		txt, fg, bg, bdr = "ON", colOK, colOKBg, colOKBdr
	}
	a.drawBtnRight(x+w, y+rh/2, btnID, txt, fg, bg, bdr, false)
	return y + rh
}

func (a *App) drawModalFields(x, y, w int32) int32 {
	s := a.surf
	for _, f := range a.modalFields {
		s.DrawText(f.label, gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + a.dp(15)}, fontSans, a.sp(9.8), fwMed, colTextSec, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
		y += a.dp(16)
		fh := a.dp(26)
		if f.multi {
			fh = a.dp(62)
		}
		s.FillBorderedRoundRect(x, y, w, fh, a.dp(7), colInset, colBorder)
		f.rect = gdi.WinRect{
			Left:   x + a.dp(8),
			Top:    y + a.dp(5),
			Right:  x + w - a.dp(8),
			Bottom: y + fh - a.dp(4),
		}
		f.shown = true
		y += fh + a.dp(7)
	}
	return y
}

// Unused helper guard if winutil imported only for clipboard elsewhere
var _ = winutil.CopyToClipboard
