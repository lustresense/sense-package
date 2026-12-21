//go:build windows

package win32

import (
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

type wizardUIState struct {
	tunnelChoice string // "shared", "subdomain", "apex", "trial", "manual"
	prefilled    bool
	changingMode bool
	domainPage   int
	pathNote     string
}

func (a *App) isTunnelActive(snap *ipc.StatusSnapshot) bool {
	if snap == nil {
		return false
	}
	return snap.Tunnel.Mode != "" && snap.Tunnel.Mode != config.TunnelOff && strings.TrimSpace(snap.Tunnel.MCPURL) != ""
}

func (a *App) createWizardControls(hInst uintptr) {
	editCls, _ := syscall.UTF16PtrFromString("EDIT")
	style := uintptr(wsChild | wsBorder | wsTabStop | esLeft | esAutoHScroll)

	a.editPrefix, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(editCls)), 0, style, 0, 0, 120, 28, a.hwnd, 1001, hInst, 0)
	a.editDomain, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(editCls)), 0, style, 0, 0, 220, 28, a.hwnd, 1002, hInst, 0)
	a.editToken, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(editCls)), 0, style, 0, 0, 320, 28, a.hwnd, 1003, hInst, 0)
	a.editPath, _, _ = procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(editCls)), 0, style, 0, 0, 140, 28, a.hwnd, 1004, hInst, 0)

	setEditText(a.editPrefix, "laptop")
	setEditText(a.editPath, "/bridgesense")
	a.applyEditFonts()
}

func (a *App) applyEditFonts() {
	for _, h := range []uintptr{a.editPrefix, a.editDomain, a.editToken, a.editPath} {
		if h != 0 && a.fontBody != 0 {
			procSendMessageW.Call(h, wmSetFont, a.fontBody, 1)
		}
	}
}

func (a *App) syncWizardControlVisibility(w int32) {
	showPrefix := false
	showDomain := false
	showToken := false
	showPath := false

	a.mu.RLock()
	curSnap := a.snap
	a.mu.RUnlock()
	if a.activeTab == 1 && (!a.isTunnelActive(curSnap) || a.wizUI.changingMode) {
		switch a.wizUI.tunnelChoice {
		case "shared":
			showDomain = true
			showPath = true
		case "subdomain":
			showPrefix = true
			showDomain = true
		case "apex":
			showDomain = true
		case "manual":
			showDomain = true
			showToken = true
		}
	}

	L := ComputeWizardLayout(w, a.dpi)
	d := func(v int32) int32 { return dp(v, a.dpi) }

	moveBox := func(h uintptr, b Box) {
		if h == 0 {
			return
		}
		procMoveWindow.Call(h, uintptr(b.Left), uintptr(b.Top), uintptr(b.Right-b.Left), uintptr(b.Bottom-b.Top), 1)
	}

	if showDomain && showPath {
		moveBox(a.editDomain, L.EditRow1Left)
		moveBox(a.editPath, L.EditRow1Right)
	} else if showPrefix && showDomain {
		prefBox := Box{L.EditRow1Full.Left, L.EditRow1Full.Top, L.DotSep.Left, L.EditRow1Full.Bottom}
		domBox := Box{L.DotSep.Right, L.EditRow1Full.Top, L.EditRow1Full.Right, L.EditRow1Full.Bottom}
		if domBox.Right-domBox.Left < d(140) {
			domBox.Right = domBox.Left + d(140)
		}
		moveBox(a.editPrefix, prefBox)
		moveBox(a.editDomain, domBox)
	} else if showDomain && showToken {
		moveBox(a.editDomain, L.EditRow1Full)
		moveBox(a.editToken, L.EditRow2)
	} else if showDomain {
		moveBox(a.editDomain, L.EditRow1Full)
	}

	setVis := func(h uintptr, vis bool) {
		if h == 0 {
			return
		}
		if vis {
			procShowWindow.Call(h, swShow)
		} else {
			procShowWindow.Call(h, swHide)
		}
	}
	setVis(a.editPrefix, showPrefix)
	setVis(a.editDomain, showDomain)
	setVis(a.editToken, showToken)
	setVis(a.editPath, showPath)
}

func (a *App) computedWizardHostname() string {
	dom := strings.TrimSpace(strings.ToLower(getEditText(a.editDomain)))
	dom = strings.TrimPrefix(strings.TrimPrefix(dom, "https://"), "http://")
	dom = strings.TrimSuffix(dom, "/")
	if a.wizUI.tunnelChoice == "shared" || a.wizUI.tunnelChoice == "apex" || a.wizUI.tunnelChoice == "manual" {
		return dom
	}
	pref := strings.TrimSpace(strings.ToLower(getEditText(a.editPrefix)))
	pref = strings.Trim(pref, ".")
	if pref == "" {
		return dom
	}
	if dom == "" {
		return pref
	}
	return pref + "." + dom
}

func (a *App) paintWizardTab(hdc uintptr, w int32, snap *ipc.StatusSnapshot, cal *calibrate.Report) {
	L := ComputeWizardLayout(w, a.dpi)
	d := func(v int32) int32 { return dp(v, a.dpi) }

	// Auto-prefill once from calibrate
	if !a.wizUI.prefilled && cal != nil {
		if len(cal.ExistingDomains) > 0 {
			if a.wizUI.tunnelChoice == "" {
				a.wizUI.tunnelChoice = "shared"
			}
			if strings.TrimSpace(getEditText(a.editDomain)) == "" {
				if a.wizUI.tunnelChoice == "shared" {
					setEditText(a.editDomain, cal.ExistingDomains[0])
				} else if parent := extractParentDomain(cal.ExistingDomains); parent != "" {
					setEditText(a.editDomain, parent)
				}
			}
		} else if a.wizUI.tunnelChoice == "" {
			a.wizUI.tunnelChoice = "subdomain"
		}
		a.wizUI.prefilled = true
	}
	if a.wizUI.tunnelChoice == "" {
		a.wizUI.tunnelChoice = "subdomain"
	}

	// Step 1: Calibrate Status Card
	calBg, calBorder := colGreenBg, colGreen
	calTitle := "1. CALIBRATE: AMAN"
	calDesc := "Siap atur tunnel bebas sesuai kebutuhan tanpa menimpa config lama."
	needCF := false
	if cal == nil {
		calBg, calBorder = colCard, colCardBorder
		calTitle = "1. CALIBRATE: MEMERIKSA..."
		calDesc = "Mengecek cloudflared, port lokal, dan tunnel eksisting..."
	} else {
		if cal.CloudflareState == calibrate.CFNotInstalled {
			needCF = true
		}
		if cal.Verdict == calibrate.VerdictBlocked {
			calBg, calBorder = colRedBg, colRed
			calTitle = "1. CALIBRATE: BENTROK PORT"
		} else if cal.Verdict == calibrate.VerdictWarn {
			calBg, calBorder = colAmberBg, colAmber
			calTitle = "1. CALIBRATE: PERHATIAN (" + string(cal.CloudflareState) + ")"
		} else {
			calTitle = "1. CALIBRATE: AMAN (" + string(cal.CloudflareState) + " | " + cal.TunnelManagement + ")"
		}
		calDesc = cal.Summary
	}
	fillRounded(hdc, toRect(L.CalCard), d(10), calBg, calBorder)
	drawText(hdc, calTitle, toRect(L.CalTitle), a.fontSmall, colText, dtLeft|dtSingleLine|dtEndEllipsis)
	drawText(hdc, calDesc, toRect(L.CalDesc), a.fontSmall, colText, dtLeft|dtSingleLine|dtEndEllipsis)
	if needCF {
		a.drawButton(hdc, "install_cf", "", "Pasang CF", toRect(L.CalBtn), colAccent, colAccent, colText)
	} else {
		a.drawButton(hdc, "calibrate", "", "Cek Ulang", toRect(L.CalBtn), colCard, colCardBorder, colText)
	}

	// Step 2: Folder Project Default
	fillRounded(hdc, toRect(L.ProjCard), d(10), colCard, colCardBorder)
	curProj := "(belum dipilih - klik Pilih Folder)"
	if snap != nil && snap.DefaultProject != "" {
		curProj = snap.DefaultProject
	} else if a.cfg != nil && len(a.cfg.AllowedRoots) > 0 {
		curProj = a.cfg.AllowedRoots[0]
	}
	drawText(hdc, "2. Folder Project Default:", toRect(L.ProjLabel), a.fontSmall, colMuted, dtLeft|dtSingleLine)
	drawText(hdc, curProj, toRect(L.ProjValue), a.fontMono, colText, dtLeft|dtSingleLine|dtEndEllipsis)
	a.drawButton(hdc, "setup_pick_folder", "", "Pilih Folder", toRect(L.ProjBtn), colBtnIdle, colCardBorder, colText)

	// Step 3: Locked Active Tunnel View OR 5-Mode Selector (strictly zero-overlap layout from L)
	fillRounded(hdc, toRect(L.TunCard), d(10), colCard, colCardBorder)

	if a.isTunnelActive(snap) && !a.wizUI.changingMode {
		modeLabel := strings.ToUpper(string(snap.Tunnel.Mode))
		if snap.Tunnel.Mode == config.TunnelShared {
			modeLabel = "SHARED /PATH"
		} else if snap.Tunnel.Mode == config.TunnelFixed {
			modeLabel = "FIXED DOMAIN"
		} else if snap.Tunnel.Mode == config.TunnelTrial {
			modeLabel = "TRIAL GRATIS"
		}
		drawText(hdc, fmt.Sprintf("3. Tunnel Aktif (%s — Terkunci)", modeLabel), toRect(L.TunHeader), a.fontBody, colGreen, dtLeft|dtSingleLine)
		innerL := L.EditRow1Full.Left
		innerR := L.EditRow1Full.Right
		drawText(hdc, "Endpoint MCP Aktif:", toRect(Box{innerL, L.ModeBtns[0].Top, innerR, L.ModeBtns[0].Top + d(18)}), a.fontSmall, colMuted, dtLeft|dtSingleLine)
		urlBox := Box{innerL, L.ModeBtns[0].Top + d(22), innerR, L.ModeBtns[0].Top + d(58)}
		fillRounded(hdc, toRect(urlBox), d(6), colBg, colAccent)
		drawText(hdc, snap.Tunnel.MCPURL, toRect(Box{urlBox.Left + d(10), urlBox.Top, urlBox.Right - d(10), urlBox.Bottom}), a.fontMono, colAccent, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

		btnY := urlBox.Bottom + d(16)
		btnH := d(34)
		a.drawButton(hdc, "copy_url", "", "Salin URL MCP", rect{innerL, btnY, innerL + d(145), btnY + btnH}, colAccent, colAccent, colText)
		a.drawButton(hdc, "restart_tunnel", "", "Restart Tunnel", rect{innerL + d(155), btnY, innerL + d(300), btnY + btnH}, colGreenBg, colGreen, colText)
		a.drawButton(hdc, "wiz_change_mode", "", "Ganti Mode Tunnel", rect{innerL + d(310), btnY, innerL + d(475), btnY + btnH}, colBtnIdle, colCardBorder, colText)

		hintY := btnY + btnH + d(14)
		hintTxt := "Tunnel sudah fix & aktif. Klik Restart Tunnel untuk reload route, atau Ganti Mode Tunnel jika ingin pindah mode."
		if snap.Tunnel.Mode == config.TunnelShared {
			hintTxt = "Tip: Gemini Web cek hostname unik — jika domain ini sudah dipakai MCP lain di Gemini Web, klik Ganti Mode -> Subdomain Baru."
		}
		drawText(hdc, hintTxt, toRect(Box{innerL, hintY, innerR, hintY + d(36)}), a.fontSmall, colMuted, dtLeft|0x10)
		return
	}

	drawText(hdc, "3. Bebas Pilih Mode Tunnel:", toRect(L.TunHeader), a.fontBody, colText, dtLeft|dtSingleLine)
	if a.isTunnelActive(snap) && a.wizUI.changingMode {
		a.drawButton(hdc, "wiz_cancel_change", "", "Batal Ganti", rect{L.TunCard.Right - d(116), L.TunHeader.Top - d(4), L.TunCard.Right - d(16), L.TunHeader.Top + d(22)}, colBtnIdle, colCardBorder, colMuted)
	}

	opts := []struct {
		id    string
		label string
	}{
		{"shared", "Numpang /path"},
		{"subdomain", "Subdomain Baru"},
		{"apex", "Domain Mentah"},
		{"trial", "Trial Gratis"},
		{"manual", "Token Manual"},
	}
	for i, o := range opts {
		bg, bd := colBtnIdle, colCardBorder
		if a.wizUI.tunnelChoice == o.id {
			bg, bd = colAccentDark, colAccent
		}
		a.drawButton(hdc, "wiz_choice", o.id, o.label, toRect(L.ModeBtns[i]), bg, bd, colText)
	}

	innerL := L.EditRow1Full.Left
	innerR := L.EditRow1Full.Right

	switch a.wizUI.tunnelChoice {
	case "trial":
		drawText(hdc, "Mode Trial Cepat (trycloudflare.com) — tanpa akun & tanpa domain.", toRect(L.LabelRow1Left), a.fontBody, colText, dtLeft|dtSingleLine)
		drawText(hdc, "URL sementara otomatis dibuat saat service aktif dan langsung bisa ditempel ke Gemini Web.", toRect(L.EditRow1Full), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
		a.drawButton(hdc, "wiz_start_trial", "", "Aktifkan Mode Trial Sekarang", rect{innerL, L.ActionY, innerL + d(250), L.ActionY + L.ActionH}, colAccent, colAccent, colText)
		drawText(hdc, "Cocok untuk tes cepat tanpa konfigurasi DNS apapun.", toRect(L.NoteBox), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)

	case "shared":
		// Multi-Domain Interactive Chip Picker (all domains detected from *.yml/*.yaml in .cloudflared)
		if cal != nil && len(cal.ExistingDomains) > 0 {
			total := len(cal.ExistingDomains)
			drawText(hdc, fmt.Sprintf("Terdeteksi (%d):", total), toRect(L.DomainPickerLabel), a.fontSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
			curDom := strings.TrimSpace(getEditText(a.editDomain))
			maxVisible := 4
			hasMore := total > 4
			if hasMore {
				maxVisible = 3
			}
			startIdx := (a.wizUI.domainPage * maxVisible) % total
			for i := 0; i < maxVisible && i < total; i++ {
				dom := cal.ExistingDomains[(startIdx+i)%total]
				bg, bd := colBtnIdle, colCardBorder
				if strings.EqualFold(curDom, dom) {
					bg, bd = colAccentDark, colAccent
				}
				a.drawButton(hdc, "wiz_pick_domain", dom, dom, toRect(L.DomainChips[i]), bg, bd, colText)
			}
			if hasMore {
				a.drawButton(hdc, "wiz_next_domains", "", "Lainnya >", toRect(L.DomainChips[3]), colCard, colAccent, colAccent)
			}
		} else {
			drawText(hdc, "Tidak ada config.yml lokal terdeteksi — ketik domain eksisting Anda di bawah.", toRect(Box{L.DomainPickerLabel.Left, L.DomainPickerLabel.Top, L.DomainChips[3].Right, L.DomainPickerLabel.Bottom}), a.fontSmall, colMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
		}
		drawText(hdc, "Domain Eksisting (mis. app.domainanda.com):", toRect(L.LabelRow1Left), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
		drawText(hdc, "Path Prefix:", toRect(L.LabelRow1Right), a.fontSmall, colMuted, dtLeft|dtSingleLine)
		host := a.computedWizardHostname()
		bp := strings.TrimSpace(getEditText(a.editPath))
		if bp == "" {
			bp = "/bridgesense"
		}
		if !strings.HasPrefix(bp, "/") {
			bp = "/" + bp
		}
		preview := fmt.Sprintf("Target URL MCP: https://%s%s/mcp  (service lama /mcp tetap aman)", host, strings.TrimRight(bp, "/"))
		if host == "" {
			preview = "Target URL MCP: https://<domain-eksisting>/bridgesense/mcp"
		}
		drawText(hdc, preview, toRect(L.Preview), a.fontMono, colAccent, dtLeft|dtSingleLine|dtEndEllipsis)
		a.drawButton(hdc, "wiz_provision_path", "", "Pasang Route Path Aman (Backup & Validate)", rect{innerL, L.ActionY, innerL + d(360), L.ActionY + L.ActionH}, colAccent, colAccent, colText)
		note := a.wizUI.pathNote
		if note == "" {
			note = "Otomatis backup config.yml, sisipkan di atas rule lama, dan validasi via cloudflared."
		}
		drawText(hdc, note, toRect(L.NoteBox), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)

	case "manual":
		drawText(hdc, "Hostname Fixed (mis. laptop.domainanda.com):", toRect(L.LabelRow1Left), a.fontSmall, colMuted, dtLeft|dtSingleLine)
		drawText(hdc, "Cloudflare TUNNEL_TOKEN (disimpan terenkripsi DPAPI):", toRect(L.LabelRow2), a.fontSmall, colMuted, dtLeft|dtSingleLine)
		a.drawButton(hdc, "wiz_apply_manual", "", "Simpan Token & Nyalakan Tunnel", rect{innerL, L.ActionY, innerL + d(260), L.ActionY + L.ActionH}, colAccent, colAccent, colText)
		drawText(hdc, "Token diteruskan lewat environment variable internal, tidak pernah ditulis ke config publik.", toRect(L.NoteBox), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)

	default: // subdomain or apex
		if a.wizUI.tunnelChoice == "apex" {
			drawText(hdc, "Domain Mentah / Apex (mis. devku.com):", toRect(L.LabelRow1Left), a.fontSmall, colMuted, dtLeft|dtSingleLine)
		} else {
			lblPref := Box{innerL, L.LabelRow1Left.Top, L.DotSep.Left, L.LabelRow1Left.Bottom}
			lblDom := Box{L.DotSep.Right, L.LabelRow1Left.Top, innerR, L.LabelRow1Left.Bottom}
			drawText(hdc, "Subdomain:", toRect(lblPref), a.fontSmall, colMuted, dtLeft|dtSingleLine)
			drawText(hdc, ".", toRect(L.DotSep), a.fontTitle, colText, dtCenter|dtVCenter|dtSingleLine)
			drawText(hdc, "Domain Induk (mis. domainanda.com):", toRect(lblDom), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
		}
		target := a.computedWizardHostname()
		preview := "Target URL MCP: https://<isi-domain>/mcp"
		if target != "" {
			preview = fmt.Sprintf("Target URL MCP: https://%s/mcp", target)
		}
		drawText(hdc, preview, toRect(L.Preview), a.fontMono, colAccent, dtLeft|dtSingleLine|dtEndEllipsis)

		wiz := tunnel.WizardStatus{Step: tunnel.WizardIdle}
		if snap != nil {
			wiz = snap.Wizard
		}

		if wiz.Active {
			a.drawButton(hdc, "wiz_cancel", "", "Batalkan Proses", rect{innerL, L.ActionY, innerL + d(150), L.ActionY + L.ActionH}, colRedBg, colRed, colText)
			if wiz.AuthURL != "" {
				a.drawButton(hdc, "wiz_open_auth", wiz.AuthURL, "Buka Browser Login Lagi", rect{innerL + d(160), L.ActionY, innerL + d(350), L.ActionY + L.ActionH}, colAccentDark, colAccent, colText)
			}
		} else if wiz.Step == tunnel.WizardNeedApexConf {
			a.drawButton(hdc, "wiz_choice", "subdomain", "Pindah ke Subdomain (Aman)", rect{innerL, L.ActionY, innerL + d(210), L.ActionY + L.ActionH}, colGreenBg, colGreen, colText)
			a.drawButton(hdc, "wiz_force_apex", "", "Tetap Timpa Apex", rect{innerL + d(220), L.ActionY, innerL + d(370), L.ActionY + L.ActionH}, colAmberBg, colAmber, colText)
		} else {
			a.drawButton(hdc, "wiz_provision", "", "Login Cloudflare & Pasang Otomatis", rect{innerL, L.ActionY, innerL + d(280), L.ActionY + L.ActionH}, colAccent, colAccent, colText)
		}

		if wiz.Message != "" {
			msgCol := colMuted
			if wiz.Step == tunnel.WizardError || wiz.Step == tunnel.WizardNeedApexConf {
				msgCol = colAmber
			} else if wiz.Step == tunnel.WizardConnected {
				msgCol = colGreen
			}
			drawText(hdc, fmt.Sprintf("[%s] %s", wiz.Step, wiz.Message), toRect(L.NoteBox), a.fontSmall, msgCol, dtLeft|dtSingleLine|dtEndEllipsis)
		} else {
			drawText(hdc, "Aman: sertifikat & config BridgeSense terisolasi penuh (tidak menyentuh ~/.cloudflared/).", toRect(L.NoteBox), a.fontSmall, colMuted, dtLeft|dtSingleLine|dtEndEllipsis)
		}
	}
}
