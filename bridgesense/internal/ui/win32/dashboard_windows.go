//go:build windows

package win32

import (
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"
)

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := activeApp
	if a == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	switch message {
	case wmEraseBkgnd:
		return 1

	case wmAppUpdate:
		var rc rect
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		a.syncWizardControlVisibility(rc.Right - rc.Left)
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case wmSize:
		var rc rect
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		a.syncWizardControlVisibility(rc.Right - rc.Left)
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case wmDpiChanged:
		newDPI := uint32(wParam & 0xFFFF)
		if newDPI >= 96 {
			a.dpi = newDPI
			a.rebuildFonts()
			var rc rect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			a.syncWizardControlVisibility(rc.Right - rc.Left)
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmCommand:
		if uint32((wParam>>16)&0xFFFF) == enChange {
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmCtlColorEdit:
		hdc := wParam
		procSetTextColor.Call(hdc, colText)
		procSetBkColor.Call(hdc, colInputBg)
		procSetBkMode.Call(hdc, opaque)
		return a.brushInputBg

	case wmPaint:
		a.paint(hwnd)
		return 0

	case wmLButtonUp:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		a.handleClick(x, y)
		return 0

	case wmTrayIcon:
		if lParam == wmLButtonUp || lParam == wmRButtonUp {
			procShowWindow.Call(hwnd, swRestore)
			procSetForegroundWindow.Call(hwnd)
		}
		return 0

	case wmClose:
		a.removeTrayIcon()
		procPostQuitMessage.Call(0)
		return 0

	case wmDestroy:
		a.removeTrayIcon()
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (a *App) handleClick(x, y int32) {
	a.mu.RLock()
	btns := make([]hitButton, len(a.buttons))
	copy(btns, a.buttons)
	snap := a.snap
	cal := a.localCal
	a.mu.RUnlock()

	for _, b := range btns {
		if x >= b.box.Left && x <= b.box.Right && y >= b.box.Top && y <= b.box.Bottom {
			switch b.id {
			case "tab_dash":
				a.activeTab = 0
				a.notifyUI()
			case "tab_wizard":
				a.activeTab = 1
				a.notifyUI()
			case "wiz_pick_domain":
				setEditText(a.editDomain, b.arg)
				a.wizUI.pathNote = ""
				a.notifyUI()
			case "wiz_next_domains":
				a.wizUI.domainPage++
				a.notifyUI()
			case "wiz_choice":
				a.wizUI.tunnelChoice = b.arg
				a.wizUI.pathNote = ""
				if cal != nil && len(cal.ExistingDomains) > 0 {
					if b.arg == "shared" {
						setEditText(a.editDomain, cal.ExistingDomains[0])
					} else if b.arg == "subdomain" {
						if parent := extractParentDomain(cal.ExistingDomains); parent != "" {
							setEditText(a.editDomain, parent)
						}
					}
				}
				a.notifyUI()
			case "copy_url":
				if snap != nil && snap.Tunnel.MCPURL != "" {
					copyToClipboard(a.hwnd, snap.Tunnel.MCPURL)
					a.setToast("URL MCP disalin ke clipboard!")
				}
			case "restart_tunnel":
				a.dispatchJob("restart_tunnel", "")
			case "wiz_change_mode":
				a.wizUI.changingMode = true
				a.notifyUI()
			case "wiz_cancel_change":
				a.wizUI.changingMode = false
				a.notifyUI()
			case "wiz_open_auth":
				openURL(b.arg)
			case "wiz_force_apex":
				a.dispatchJob("wiz_provision", "force")
			default:
				a.dispatchJob(b.id, b.arg)
			}
			return
		}
	}
}

func (a *App) paint(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	var rc rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w <= 0 || h <= 0 {
		return
	}

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	bmp, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
	defer func() {
		procSelectObject.Call(memDC, oldBmp)
		procDeleteObject.Call(bmp)
		procDeleteDC.Call(memDC)
	}()

	bgBrush, _, _ := procCreateSolidBrush.Call(colBg)
	procFillRect.Call(memDC, uintptr(unsafe.Pointer(&rc)), bgBrush)
	procDeleteObject.Call(bgBrush)

	a.mu.RLock()
	snap := a.snap
	cal := a.localCal
	toast := a.toast
	a.mu.RUnlock()

	a.buttons = a.buttons[:0]
	L := ComputeWizardLayout(w, a.dpi)
	d := func(v int32) int32 { return dp(v, a.dpi) }
	pad := L.Pad

	// Header Card
	fillRounded(memDC, toRect(L.HeaderCard), d(12), colCard, colCardBorder)
	dotCol := colRed
	statusTxt := "SERVICE OFFLINE"
	if snap != nil {
		dotCol = colGreen
		statusTxt = fmt.Sprintf("ONLINE  |  %s  |  v%s", snap.ListenMCP, snap.Version)
	}
	dotBrush, _, _ := procCreateSolidBrush.Call(dotCol)
	dotPen, _, _ := procCreatePen.Call(psSolid, 1, dotCol)
	ob, _, _ := procSelectObject.Call(memDC, dotBrush)
	op, _, _ := procSelectObject.Call(memDC, dotPen)
	hy := L.HeaderCard.Top
	logoSz := d(34)
	if a.headerLogoIcon != 0 {
		procDrawIconEx.Call(memDC, uintptr(pad+d(14)), uintptr(hy+d(15)), a.headerLogoIcon, uintptr(logoSz), uintptr(logoSz), 0, 0, diNormal)
	}
	// Crisp status dot beside status subtitle
	procEllipse.Call(memDC, uintptr(pad+d(58)), uintptr(hy+d(40)), uintptr(pad+d(66)), uintptr(hy+d(48)))
	procSelectObject.Call(memDC, ob)
	procSelectObject.Call(memDC, op)
	procDeleteObject.Call(dotBrush)
	procDeleteObject.Call(dotPen)

	drawText(memDC, "BridgeSense", rect{pad + d(58), hy + d(10), pad + d(240), hy + d(36)}, a.fontTitle, colText, dtLeft|dtSingleLine)
	drawText(memDC, statusTxt, rect{pad + d(72), hy + d(36), w - d(270), hy + d(54)}, a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)

	if snap != nil {
		modeBg, modeBd := colGreenBg, colGreen
		modeLabel := "MODE: SAFE"
		if snap.Mode == config.ModeYolo {
			modeBg, modeBd = colAmberBg, colAmber
			modeLabel = fmt.Sprintf("YOLO (%dm)", (snap.YoloLockSecLeft+59)/60)
		}
		a.drawButton(memDC, "toggle_mode", "", modeLabel, rect{w - pad - d(226), hy + d(16), w - pad - d(116), hy + d(48)}, modeBg, modeBd, colText)
		a.drawButton(memDC, "kill", "", "Kill Switch", rect{w - pad - d(108), hy + d(16), w - pad - d(12), hy + d(48)}, colRedBg, colRed, colText)
	}

	// Navigation Tabs (clean, no in-app Uninstall button — Windows uninstall lives natively in Windows Settings > Apps!)
	t0Bg, t0Bd := colBtnIdle, colCardBorder
	t1Bg, t1Bd := colBtnIdle, colCardBorder
	if a.activeTab == 0 {
		t0Bg, t0Bd = colAccentDark, colAccent
	} else {
		t1Bg, t1Bd = colAccentDark, colAccent
	}
	a.drawButton(memDC, "tab_dash", "", "Dashboard", rect{pad, L.TabRowY, pad + d(130), L.TabRowY + L.TabH}, t0Bg, t0Bd, colText)
	a.drawButton(memDC, "tab_wizard", "", "Setup Bebas & Tunnel", rect{pad + d(138), L.TabRowY, pad + d(330), L.TabRowY + L.TabH}, t1Bg, t1Bd, colText)

	if a.activeTab == 1 {
		a.paintWizardTab(memDC, w, snap, cal)
	} else {
		a.paintDashboardTab(memDC, w, h, L.CalCard.Top, snap, cal)
	}

	if toast != "" {
		drawText(memDC, toast, rect{pad, h - d(28), w - pad, h - d(8)}, a.fontSmall, colAccent, dtLeft|dtSingleLine|dtEndEllipsis)
	}

	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (a *App) paintDashboardTab(hdc uintptr, w, h, y int32, snap *ipc.StatusSnapshot, cal *calibrate.Report) {
	d := func(v int32) int32 { return dp(v, a.dpi) }
	pad := d(18)

	if snap == nil {
		cardH := d(130)
		fillRounded(hdc, rect{pad, y, w - pad, y + cardH}, d(10), colCard, colCardBorder)
		drawText(hdc, "Background service BridgeSense belum berjalan.", rect{pad + d(16), y + d(18), w - pad - d(16), y + d(42)}, a.fontBody, colText, dtLeft|dtSingleLine)
		drawText(hdc, "Klik tombol di bawah untuk menyalakan service lokal (port 44570 / 44571).", rect{pad + d(16), y + d(44), w - pad - d(16), y + d(66)}, a.fontSmall, colMuted, dtLeft|dtSingleLine)
		a.drawButton(hdc, "start_service", "", "Nyalakan Service", rect{pad + d(16), y + d(76), pad + d(180), y + d(110)}, colAccent, colAccent, colText)
		a.drawButton(hdc, "tab_wizard", "", "Buka Setup Bebas", rect{pad + d(192), y + d(76), pad + d(356), y + d(110)}, colBtnIdle, colCardBorder, colText)
		return
	}

	// Tunnel Card
	tunH := d(104)
	fillRounded(hdc, rect{pad, y, w - pad, y + tunH}, d(10), colCard, colCardBorder)
	tTitle := fmt.Sprintf("TUNNEL [%s] - %s", strings.ToUpper(string(snap.Tunnel.Mode)), snap.Tunnel.State)
	tCol := colMuted
	if snap.Tunnel.State == tunnel.StateConnected {
		tCol = colGreen
	} else if snap.Tunnel.State == tunnel.StateError {
		tCol = colRed
	}
	drawText(hdc, tTitle, rect{pad + d(16), y + d(12), w - pad - d(220), y + d(32)}, a.fontSmall, tCol, dtLeft|dtSingleLine)
	a.drawButton(hdc, "tab_wizard", "", "Atur Tunnel", rect{w - pad - d(112), y + d(10), w - pad - d(12), y + d(38)}, colAccentDark, colAccent, colText)

	urlText := snap.Tunnel.MCPURL
	if urlText == "" {
		if snap.Tunnel.LastError != "" {
			urlText = "Error: " + snap.Tunnel.LastError
		} else {
			urlText = "Menunggu koneksi tunnel... (atur di tab Setup Bebas & Tunnel)"
		}
	}
	drawText(hdc, urlText, rect{pad + d(16), y + d(44), w - pad - d(242), y + d(70)}, a.fontMono, colText, dtLeft|dtSingleLine|dtEndEllipsis)
	if snap.Tunnel.MCPURL != "" {
		a.drawButton(hdc, "restart_tunnel", "", "Restart Tunnel", rect{w - pad - d(234), y + d(46), w - pad - d(118), y + d(76)}, colGreenBg, colGreen, colText)
		a.drawButton(hdc, "copy_url", "", "Salin URL", rect{w - pad - d(112), y + d(46), w - pad - d(12), y + d(76)}, colAccent, colAccent, colText)
	}
	if cal != nil {
		drawText(hdc, "Calibrate: "+cal.Summary, rect{pad + d(16), y + d(76), w - pad - d(16), y + d(96)}, a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
	}
	y += tunH + d(12)

	// Build deduplicated Multi-Door & Workspace Folders list
	type wsItem struct {
		path     string
		doorName string
		doorOpen bool
		isFav    bool
		isSel    bool
	}
	doorByPath := map[string]config.DoorConfig{}
	openDoorsCount := 0
	for _, dr := range snap.Doors {
		doorByPath[strings.ToLower(filepath.Clean(dr.Path))] = dr
		if dr.Open {
			openDoorsCount++
		}
	}
	seenWS := map[string]bool{}
	var wsItems []wsItem
	addWS := func(p string, fav bool) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := strings.ToLower(filepath.Clean(p))
		if seenWS[key] {
			return
		}
		seenWS[key] = true
		isSel := strings.EqualFold(filepath.Clean(p), filepath.Clean(snap.DefaultProject))
		dName := config.DoorSlug(p)
		dOpen := isSel
		if dr, ok := doorByPath[key]; ok {
			dName = dr.Name
			dOpen = dr.Open
		}
		wsItems = append(wsItems, wsItem{path: p, doorName: dName, doorOpen: dOpen, isFav: fav, isSel: isSel})
	}
	for _, dr := range snap.Doors {
		if dr.Open {
			addWS(dr.Path, false)
		}
	}
	for _, f := range snap.FavoriteFolders {
		addWS(f, true)
	}
	for _, r := range snap.RecentFolders {
		addWS(r, false)
	}
	if snap.DefaultProject != "" {
		addWS(snap.DefaultProject, false)
	}
	// Sync favorite flag for items added via Doors first
	favSet := map[string]bool{}
	for _, f := range snap.FavoriteFolders {
		favSet[strings.ToLower(filepath.Clean(f))] = true
	}
	for i := range wsItems {
		if favSet[strings.ToLower(filepath.Clean(wsItems[i].path))] {
			wsItems[i].isFav = true
		}
	}

	// Card 2: PINTU (MULTI-DOOR PARALLEL WORKSPACES)
	maxWS := len(wsItems)
	if maxWS > 4 {
		maxWS = 4
	}
	wsH := d(74)
	if maxWS > 0 {
		wsH = d(44) + int32(maxWS)*d(32) + d(8)
	}
	fillRounded(hdc, rect{pad, y, w - pad, y + wsH}, d(10), colCard, colCardBorder)
	drawText(hdc, fmt.Sprintf("PINTU AKTIF (%d TERBUKA / %d FOLDER)  •  Multi-Door Paralel 1 Akun Gemini", openDoorsCount, len(wsItems)), rect{pad + d(16), y + d(12), w - pad - d(150), y + d(32)}, a.fontSmall, colAccent, dtLeft|dtSingleLine|dtEndEllipsis)
	a.drawButton(hdc, "ws_add", "", "+ Buka Pintu", rect{w - pad - d(138), y + d(8), w - pad - d(12), y + d(36)}, colAccent, colAccent, colText)
	if maxWS == 0 {
		drawText(hdc, "Belum ada pintu terbuka. Klik '+ Buka Pintu' (Explorer Windows) untuk membuka folder project.", rect{pad + d(16), y + d(42), w - pad - d(16), y + d(64)}, a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
	} else {
		ry := y + d(42)
		for i := 0; i < maxWS; i++ {
			it := wsItems[i]
			starLbl := "☆"
			starBg, starBd, starTxt := colCard, colCardBorder, colMuted
			if it.isFav {
				starLbl = "★"
				starBg, starBd, starTxt = colAmberBg, colAmber, colAmber
			}
			a.drawButton(hdc, "ws_fav", it.path, starLbl, rect{pad + d(14), ry, pad + d(42), ry + d(26)}, starBg, starBd, starTxt)
			label := fmt.Sprintf("[%s]  %s", it.doorName, it.path)
			txtCol := colText
			if it.doorOpen {
				txtCol = colGreen
			}
			drawText(hdc, label, rect{pad + d(50), ry + d(3), w - pad - d(206), ry + d(25)}, a.fontMono, txtCol, dtLeft|dtSingleLine|dtEndEllipsis)
			if it.doorOpen {
				a.drawButton(hdc, "ws_door_toggle", it.path, "TERBUKA", rect{w - pad - d(198), ry, w - pad - d(120), ry + d(26)}, colGreenBg, colGreen, colText)
			} else {
				a.drawButton(hdc, "ws_door_toggle", it.path, "TERKUNCI", rect{w - pad - d(198), ry, w - pad - d(120), ry + d(26)}, colCard, colCardBorder, colMuted)
			}
			if it.isSel {
				a.drawButton(hdc, "ws_select", it.path, "UTAMA", rect{w - pad - d(114), ry, w - pad - d(46), ry + d(26)}, colAccentDark, colAccent, colText)
			} else {
				a.drawButton(hdc, "ws_select", it.path, "Utama", rect{w - pad - d(114), ry, w - pad - d(46), ry + d(26)}, colBtnIdle, colCardBorder, colMuted)
			}
			a.drawButton(hdc, "ws_del", it.path, "×", rect{w - pad - d(40), ry, w - pad - d(12), ry + d(26)}, colCard, colCardBorder, colMuted)
			ry += d(32)
		}
	}
	y += wsH + d(10)

	// Card 3: Auto-hide INBOX card (appears ONLY when pending pairing requests exist)
	if len(snap.Pending) > 0 {
		p := snap.Pending[0]
		targetDir := snap.DefaultProject
		if targetDir == "" && len(wsItems) > 0 {
			targetDir = wsItems[0].path
		}
		inH := d(98)
		fillRounded(hdc, rect{pad, y, w - pad, y + inH}, d(10), colAmberBg, colAmber)
		drawText(hdc, fmt.Sprintf("PERMINTAAN BARU: %s  (PIN %s)", p.ClientName, p.PIN), rect{pad + d(16), y + d(10), w - pad - d(16), y + d(30)}, a.fontBody, colText, dtLeft|dtSingleLine)
		targetHint := "Target Folder: (belum dipilih — klik Browse Lain atau pilih folder di atas)"
		if targetDir != "" {
			targetHint = "Target Folder: " + targetDir
		}
		drawText(hdc, targetHint, rect{pad + d(16), y + d(32), w - pad - d(16), y + d(52)}, a.fontMono, colText, dtLeft|dtSingleLine|dtEndEllipsis)
		if targetDir != "" {
			a.drawButton(hdc, "approve_active", p.ReqID, "Izinkan ke Folder Aktif", rect{pad + d(16), y + d(58), pad + d(216), y + d(88)}, colGreen, colGreen, colText)
			a.drawButton(hdc, "approve", p.ReqID, "Browse Folder Lain...", rect{pad + d(226), y + d(58), pad + d(392), y + d(88)}, colAccentDark, colAccent, colText)
			a.drawButton(hdc, "deny", p.ReqID, "Tolak", rect{pad + d(402), y + d(58), pad + d(482), y + d(88)}, colRedBg, colRed, colText)
		} else {
			a.drawButton(hdc, "approve", p.ReqID, "Pilih Folder & Izinkan", rect{pad + d(16), y + d(58), pad + d(210), y + d(88)}, colGreen, colGreen, colText)
			a.drawButton(hdc, "deny", p.ReqID, "Tolak", rect{pad + d(222), y + d(58), pad + d(306), y + d(88)}, colRedBg, colRed, colText)
		}
		y += inH + d(10)
	}

	// Card 4: Active Sessions Card (Multi-Session: Chat A -> Folder A, Chat B -> Folder B)
	maxSes := len(snap.Sessions)
	if maxSes > 3 {
		maxSes = 3
	}
	sesH := d(72)
	if maxSes > 0 {
		sesH = d(36) + int32(maxSes)*d(32) + d(8)
	}
	fillRounded(hdc, rect{pad, y, w - pad, y + sesH}, d(10), colCard, colCardBorder)
	drawText(hdc, fmt.Sprintf("SESI AKTIF (%d)  •  %d Pintu Terbuka (Multi-Door Paralel)", len(snap.Sessions), openDoorsCount), rect{pad + d(16), y + d(10), w - pad - d(16), y + d(28)}, a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
	if maxSes == 0 {
		drawText(hdc, "Belum ada sesi Gemini terhubung. Tempel URL MCP di atas ke Gemini Web.", rect{pad + d(16), y + d(36), w - pad - d(16), y + d(60)}, a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
	} else {
		sy := y + d(34)
		for i := 0; i < maxSes; i++ {
			s := snap.Sessions[i]
			line := fmt.Sprintf("%s  ->  %s  (%d calls)", s.ClientName, s.Project, s.CallCount)
			drawText(hdc, line, rect{pad + d(16), sy + d(3), w - pad - d(190), sy + d(25)}, a.fontMono, colText, dtLeft|dtSingleLine|dtEndEllipsis)
			a.drawButton(hdc, "session_rebind", s.SessionID, "Ganti Folder", rect{w - pad - d(180), sy, w - pad - d(80), sy + d(26)}, colAccentDark, colAccent, colText)
			a.drawButton(hdc, "session_revoke", s.SessionID, "Putus", rect{w - pad - d(72), sy, w - pad - d(12), sy + d(26)}, colRedBg, colRed, colText)
			sy += d(32)
		}
	}
	y += sesH + d(10)

	// Card 5: Recent Activity Logs
	logH := h - y - d(32)
	if logH > d(56) {
		fillRounded(hdc, rect{pad, y, w - pad, y + logH}, d(10), colCard, colCardBorder)
		drawText(hdc, "AKTIVITAS TERBARU", rect{pad + d(16), y + d(10), w - pad - d(16), y + d(28)}, a.fontSmall, colMuted, dtLeft|dtSingleLine)
		start := len(snap.RecentLogs) - 4
		if start < 0 {
			start = 0
		}
		ly := y + d(32)
		for i := start; i < len(snap.RecentLogs); i++ {
			l := snap.RecentLogs[i]
			drawText(hdc, fmt.Sprintf("%s  %s", l.TS, l.Message), rect{pad + d(16), ly, w - pad - d(16), ly + d(20)}, a.fontMono, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
			ly += d(22)
		}
	}
}
