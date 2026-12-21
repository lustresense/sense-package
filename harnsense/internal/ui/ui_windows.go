//go:build windows

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/lustresense/harnsense/assets"
	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/calibrate"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/embed"
	"github.com/lustresense/harnsense/internal/gdi"
	"github.com/lustresense/harnsense/internal/lifecycle"
	"github.com/lustresense/harnsense/internal/proc"
	"github.com/lustresense/harnsense/internal/setup"
	"github.com/lustresense/harnsense/internal/tray"
	"github.com/lustresense/harnsense/internal/winutil"
	"golang.org/x/sys/windows"
)

const WindowTitle = "HarnSense — Unified AI Session Hub"

type ActiveTab int

const (
	TabCalibrate ActiveTab = iota
	TabSessions
	TabBrain
	TabSystem
)

type BrainFile int

const (
	BrainSoul BrainFile = iota
	BrainUser
	BrainMemory
)

type palette struct {
	bg         gdi.Color
	surface    gdi.Color
	surfaceAlt gdi.Color
	ink        gdi.Color
	muted      gdi.Color
	accent     gdi.Color
	cyan       gdi.Color
	green      gdi.Color
	amber      gdi.Color
	red        gdi.Color
	border     gdi.Color
}

func getPalette(dark bool) palette {
	if dark {
		return palette{
			bg:         gdi.RGB(0x121316),
			surface:    gdi.RGB(0x1B1D22),
			surfaceAlt: gdi.RGB(0x23262D),
			ink:        gdi.RGB(0xF3F1EC),
			muted:      gdi.RGB(0x9A9EA8),
			accent:     gdi.RGB(0xF59E0B),
			cyan:       gdi.RGB(0x38BDF8),
			green:      gdi.RGB(0x10B981),
			amber:      gdi.RGB(0xE4AE3E),
			red:        gdi.RGB(0xEF4444),
			border:     gdi.RGBA(255, 255, 255, 24),
		}
	}
	return palette{
		bg:         gdi.RGB(0xF7F4EC),
		surface:    gdi.RGB(0xFFFDF9),
		surfaceAlt: gdi.RGB(0xEEEAE0),
		ink:        gdi.RGB(0x16171A),
		muted:      gdi.RGB(0x686A70),
		accent:     gdi.RGB(0xD97706),
		cyan:       gdi.RGB(0x0284C7),
		green:      gdi.RGB(0x059669),
		amber:      gdi.RGB(0xB45309),
		red:        gdi.RGB(0xDC2626),
		border:     gdi.RGBA(20, 20, 24, 28),
	}
}

type hitBox struct {
	rect    gdi.WinRect
	onClick func()
	cursor  bool
}

const (
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmEraseBkgnd    = 0x0014
	wmSetCursor     = 0x0020
	wmGetMinMaxInfo = 0x0024
	wmCommand       = 0x0111
	wmCtlColorEd    = 0x0133
	wmCtlColorSt    = 0x0138
	wmMouseMove     = 0x0200
	wmLButtonDown   = 0x0201
	wmMouseWheel    = 0x020A
	wmUserRefresh   = 0x8010

	enChange = 0x0300

	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVScroll          = 0x00200000
	wsBorder           = 0x00800000
	wsClipChildren     = 0x02000000

	esLeft        = 0x0000
	esMultiline   = 0x0004
	esAutoHScroll = 0x0080
	esAutoVScroll = 0x0040
	esReadOnly    = 0x0800
	esWantReturn  = 0x1000

	wmSetFont = 0x0030
	swHide    = 0
	swShow    = 5
	idcArrow  = 32512
	idcHand   = 32649
	htClient  = 1

	idEdBrain = 3001
)

type pt32 struct{ x, y int32 }

type minMaxInfo struct {
	reserved     pt32
	maxSize      pt32
	maxPosition  pt32
	minTrackSize pt32
	maxTrackSize pt32
}

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modGdi32    = windows.NewLazySystemDLL("gdi32.dll")

	procGetModuleHandleW  = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW  = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW   = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW    = modUser32.NewProc("DefWindowProcW")
	procGetMessageW       = modUser32.NewProc("GetMessageW")
	procTranslateMessage  = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW  = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage   = modUser32.NewProc("PostQuitMessage")
	procPostMessageW      = modUser32.NewProc("PostMessageW")
	procSendMessageW      = modUser32.NewProc("SendMessageW")
	procInvalidateRect    = modUser32.NewProc("InvalidateRect")
	procBeginPaint        = modUser32.NewProc("BeginPaint")
	procEndPaint          = modUser32.NewProc("EndPaint")
	procGetClientRect     = modUser32.NewProc("GetClientRect")
	procMoveWindow        = modUser32.NewProc("MoveWindow")
	procShowWindow        = modUser32.NewProc("ShowWindow")
	procGetWindowTextLenW = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW    = modUser32.NewProc("GetWindowTextW")
	procSetWindowTextW    = modUser32.NewProc("SetWindowTextW")
	procLoadCursorW       = modUser32.NewProc("LoadCursorW")
	procSetCursor         = modUser32.NewProc("SetCursor")
	procSetTextColor      = modGdi32.NewProc("SetTextColor")
	procSetBkColor        = modGdi32.NewProc("SetBkColor")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     gdi.WinRect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      pt32
}

type App struct {
	mu           sync.Mutex
	cfg          *config.Config
	hwnd         uintptr
	surf         *gdi.Surface
	logoImg      uintptr
	trayIcon     *tray.Tray
	allowExit    atomic.Bool
	darkMode     bool
	tab          ActiveTab
	width        int32
	height       int32
	scrollY      int32
	maxScrollY   int32
	hoverX       int32
	hoverY       int32
	lastHoverIdx int
	hits         []hitBox
	editBrush    uintptr
	editBrushLit uintptr
	editFont     uintptr

	bannerOK  bool
	bannerMsg string

	// Native EDIT child windows (ONLY touched on UI thread!)
	edSearch     uintptr
	edTranscript uintptr
	edBrain      uintptr
	edQuickFact  uintptr
	edTag        uintptr
	edQuarantine uintptr
	edRouterURL  uintptr
	edRouterMod  uintptr

	// Pending UI-thread text updates posted by background workers
	hasPendingTranscript bool
	pendingTranscript    string
	hasPendingBrain      bool
	pendingBrain         string
	clearQuickFact       bool
	clearTagInput        bool
	clearSearchInput     bool

	// Async loading flags
	loadingSessions  bool
	loadingCalibrate bool
	loadingBloat     bool

	// Calibrate state
	plan            *calibrate.Plan
	calibrationLogs []setup.StepLog

	// Sessions state
	topicIdx    int
	harnessIdx  int
	sessions    []db.SessionSummary
	searchHits  []db.SearchHit
	selectedSID string
	dbStats     *db.DBStats
	dbSizeMB    float64

	// Brain state
	brainFile  BrainFile
	quickScope string

	// System state
	bloatEntries []calibrate.BloatEntry
}

var (
	activeApp *App
	topicList = []string{"all", "pa", "gestouch", "snapgent", "kuliah-genai", "harn", "general"}
	harnList  = []string{"all", "claude_code", "agy", "omp"}
)

func Run(cfg *config.Config, openCalibrate, startMinimized bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := gdi.Init(); err != nil {
		return err
	}
	defer gdi.Shutdown()

	a := &App{
		cfg:          cfg,
		surf:         gdi.NewSurface(),
		logoImg:      gdi.LoadPNG(assets.LogoColorPNG),
		darkMode:     true,
		tab:          TabSessions,
		width:        1040,
		height:       700,
		lastHoverIdx: -1,
		brainFile:    BrainMemory,
		quickScope:   "memory",
		plan: &calibrate.Plan{
			DataDir:             cfg.DataDir,
			InstallSweepTask:    true,
			EnableTrayAutostart: true,
		},
		loadingSessions:  true,
		loadingCalibrate: true,
		loadingBloat:     true,
	}
	if openCalibrate {
		a.tab = TabCalibrate
	}
	activeApp = a
	defer func() {
		if a.logoImg != 0 {
			gdi.FreeImage(a.logoImg)
		}
		if a.editBrush != 0 {
			gdi.DeleteObject(a.editBrush)
		}
		if a.editBrushLit != 0 {
			gdi.DeleteObject(a.editBrushLit)
		}
		a.surf.Close()
	}()

	a.editBrush = gdi.CreateSolidBrushWin32(gdi.RGB(0x23262D))
	a.editBrushLit = gdi.CreateSolidBrushWin32(gdi.RGB(0xEEEAE0))

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("HarnSenseMainWindow")
	titlePtr, _ := syscall.UTF16PtrFromString(WindowTitle)
	cursorArrow, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(mainWndProc),
		hInstance:     hInst,
		hCursor:       cursorArrow,
		lpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	x, y := winutil.CenterPos(a.width, a.height)
	hwnd, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(clsName)), uintptr(unsafe.Pointer(titlePtr)),
		wsOverlappedWindow|wsClipChildren,
		uintptr(x), uintptr(y), uintptr(a.width), uintptr(a.height),
		0, 0, hInst, 0,
	)
	a.hwnd = hwnd
	winutil.ApplyWindowChrome(hwnd, a.darkMode)
	a.createChildEdits(hInst)
	a.syncSystemEditsFromConfig()

	a.trayIcon = tray.Start(assets.LogoColorPNG, "HarnSense — Unified AI Session Hub (Lustresense)", func(ev tray.Event) {
		switch ev {
		case tray.EventShow:
			winutil.ShowWindow(a.hwnd)
		case tray.EventCalibrate:
			a.mu.Lock()
			a.tab = TabCalibrate
			a.scrollY = 0
			a.mu.Unlock()
			winutil.ShowWindow(a.hwnd)
			a.requestRepaint()
			a.scanDeviceAsync(false)
		case tray.EventSweepNow:
			go a.runSweepAsync()
		case tray.EventQuit:
			a.allowExit.Store(true)
			winutil.RequestClose(a.hwnd)
		}
	})
	defer a.trayIcon.Stop()

	if !startMinimized {
		winutil.ShowWindow(hwnd)
	}
	a.layoutEdits()

	a.refreshSessionsAsync()
	a.loadBrainFileAsync()
	a.scanDeviceAsync(false)
	a.auditBloatAsync(false)

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (a *App) createChildEdits(hInst uintptr) {
	editCls, _ := syscall.UTF16PtrFromString("EDIT")
	empty, _ := syscall.UTF16PtrFromString("")
	a.editFont = a.surf.Font("Segoe UI", 14, 400)
	monoFont := a.surf.Font("Consolas", 13, 400)

	mk := func(style uintptr, font uintptr, id uintptr) uintptr {
		h, _, _ := procCreateWindowExW.Call(
			0, uintptr(unsafe.Pointer(editCls)), uintptr(unsafe.Pointer(empty)),
			wsChild|wsBorder|style,
			0, 0, 10, 10, a.hwnd, id, hInst, 0,
		)
		_, _, _ = procSendMessageW.Call(h, wmSetFont, font, 1)
		return h
	}

	a.edSearch = mk(esLeft|esAutoHScroll, a.editFont, 0)
	a.edTag = mk(esLeft|esAutoHScroll, a.editFont, 0)
	a.edQuickFact = mk(esLeft|esAutoHScroll, a.editFont, 0)
	a.edTranscript = mk(esLeft|esMultiline|esAutoVScroll|wsVScroll|esReadOnly, monoFont, 0)
	a.edBrain = mk(esLeft|esMultiline|esAutoVScroll|wsVScroll|esWantReturn, monoFont, idEdBrain)
	a.edQuarantine = mk(esLeft|esAutoHScroll, a.editFont, 0)
	a.edRouterURL = mk(esLeft|esAutoHScroll, a.editFont, 0)
	a.edRouterMod = mk(esLeft|esAutoHScroll, a.editFont, 0)
}

func (a *App) syncSystemEditsFromConfig() {
	setEditText(a.edQuarantine, strconv.FormatUint(a.cfg.Lifecycle.QuarantineDays, 10))
	setEditText(a.edRouterURL, a.cfg.Distiller.BaseURL)
	setEditText(a.edRouterMod, a.cfg.Distiller.Model)
}

func (a *App) applyPendingEditUpdates() {
	a.mu.Lock()
	hasTx, tx := a.hasPendingTranscript, a.pendingTranscript
	a.hasPendingTranscript = false
	hasBr, br := a.hasPendingBrain, a.pendingBrain
	a.hasPendingBrain = false
	clrQF := a.clearQuickFact
	a.clearQuickFact = false
	clrTag := a.clearTagInput
	a.clearTagInput = false
	clrSearch := a.clearSearchInput
	a.clearSearchInput = false
	a.mu.Unlock()

	if hasTx {
		setEditText(a.edTranscript, tx)
	}
	if hasBr {
		setEditText(a.edBrain, br)
	}
	if clrQF {
		setEditText(a.edQuickFact, "")
	}
	if clrTag {
		setEditText(a.edTag, "")
	}
	if clrSearch {
		setEditText(a.edSearch, "")
	}
}

func (a *App) layoutEdits() {
	show := func(h uintptr, vis bool, x, y, w, ht int32) {
		if h == 0 {
			return
		}
		if vis {
			_, _, _ = procMoveWindow.Call(h, uintptr(x), uintptr(y), uintptr(w), uintptr(ht), 1)
			_, _, _ = procShowWindow.Call(h, swShow)
		} else {
			_, _, _ = procShowWindow.Call(h, swHide)
		}
	}

	a.mu.Lock()
	tab := a.tab
	banner := a.bannerMsg
	selSID := a.selectedSID
	w := a.width
	h := a.height
	scrollY := a.scrollY
	a.mu.Unlock()

	topOff := int32(72)
	if banner != "" {
		topOff += 44
	}
	if w < 600 {
		w = 600
	}
	if h < 450 {
		h = 450
	}

	if tab == TabSessions {
		show(a.edSearch, true, 34, topOff+46, 260, 28)
		leftW := int32(float64(w-56) * 0.38)
		if leftW < 250 {
			leftW = 250
		}
		rx := 24 + leftW + 12
		rw := w - rx - 24
		txTop := topOff + 100
		if selSID != "" {
			show(a.edTag, true, rx+102, txTop+8, 120, 26)
			show(a.edTranscript, true, rx+10, txTop+44, rw-20, h-txTop-64)
		} else {
			show(a.edTag, false, 0, 0, 0, 0)
			show(a.edTranscript, true, rx+10, txTop+12, rw-20, h-txTop-32)
		}
	} else {
		show(a.edSearch, false, 0, 0, 0, 0)
		show(a.edTag, false, 0, 0, 0, 0)
		show(a.edTranscript, false, 0, 0, 0, 0)
	}

	if tab == TabBrain {
		show(a.edQuickFact, true, 160, topOff+54, w-390, 28)
		show(a.edBrain, true, 24, topOff+104, w-48, h-topOff-124)
	} else {
		show(a.edQuickFact, false, 0, 0, 0, 0)
		show(a.edBrain, false, 0, 0, 0, 0)
	}

	if tab == TabSystem && scrollY < 60 {
		rowY := topOff + 114 - scrollY
		show(a.edQuarantine, true, 152, rowY, 54, 26)
		show(a.edRouterURL, true, 316, rowY, 240, 26)
		show(a.edRouterMod, true, 620, rowY, 170, 26)
	} else {
		show(a.edQuarantine, false, 0, 0, 0, 0)
		show(a.edRouterURL, false, 0, 0, 0, 0)
		show(a.edRouterMod, false, 0, 0, 0, 0)
	}
}

func getEditText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	n, _, _ := procGetWindowTextLenW.Call(hwnd)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	return strings.ReplaceAll(syscall.UTF16ToString(buf), "\r\n", "\n")
}

func setEditText(hwnd uintptr, text string) {
	if hwnd == 0 {
		return
	}
	crlf := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	ptr, _ := syscall.UTF16PtrFromString(crlf)
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
}

func (a *App) requestRepaint() {
	if a.hwnd != 0 {
		_, _, _ = procPostMessageW.Call(a.hwnd, wmUserRefresh, 0, 0)
	}
}

func (a *App) setBanner(ok bool, msg string) {
	a.mu.Lock()
	a.bannerOK = ok
	a.bannerMsg = msg
	a.mu.Unlock()
	a.requestRepaint()
}

func (a *App) refreshSessionsAsync() {
	a.mu.Lock()
	a.loadingSessions = true
	dbPath := a.cfg.DBPath()
	topic := topicList[a.topicIdx]
	harn := harnList[a.harnessIdx]
	a.mu.Unlock()
	a.requestRepaint()

	go func() {
		hub, err := db.Open(dbPath)
		if err != nil {
			a.mu.Lock()
			a.loadingSessions = false
			a.mu.Unlock()
			a.requestRepaint()
			return
		}
		defer hub.Close()
		sessions, _ := hub.ListSessions(topic, harn, "", 50)
		stats, _ := hub.Stats()
		var szMB float64
		if info, err := os.Stat(dbPath); err == nil {
			szMB = float64(info.Size()) / (1024.0 * 1024.0)
		}
		a.mu.Lock()
		a.sessions = sessions
		a.dbStats = stats
		a.dbSizeMB = szMB
		a.loadingSessions = false
		a.mu.Unlock()
		a.requestRepaint()
	}()
}

func (a *App) runSearchAsync(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		a.mu.Lock()
		a.searchHits = nil
		a.mu.Unlock()
		a.refreshSessionsAsync()
		return
	}
	a.mu.Lock()
	dbPath := a.cfg.DBPath()
	embCfg := a.cfg.Embeddings
	topic := topicList[a.topicIdx]
	harn := harnList[a.harnessIdx]
	a.loadingSessions = true
	a.mu.Unlock()
	a.requestRepaint()

	go func() {
		hub, err := db.Open(dbPath)
		if err != nil {
			a.mu.Lock()
			a.loadingSessions = false
			a.mu.Unlock()
			a.setBanner(false, "DB error: "+err.Error())
			return
		}
		defer hub.Close()
		emb := embed.New(embCfg)
		hits, err := hub.SearchHybrid(q, topic, harn, "hybrid", 20, emb)
		a.mu.Lock()
		a.loadingSessions = false
		if err == nil {
			a.searchHits = hits
		}
		a.mu.Unlock()
		if err != nil {
			a.setBanner(false, "Search error: "+err.Error())
			return
		}
		a.requestRepaint()
	}()
}

func (a *App) loadTranscriptAsync(sid string) {
	a.mu.Lock()
	a.selectedSID = sid
	a.hasPendingTranscript = true
	a.pendingTranscript = "Memuat transkrip..."
	dbPath := a.cfg.DBPath()
	a.mu.Unlock()
	a.requestRepaint()

	go func() {
		hub, err := db.Open(dbPath)
		if err != nil {
			a.setBanner(false, "DB error: "+err.Error())
			return
		}
		defer hub.Close()
		txt, err := hub.ReadSessionTranscript(sid, 0, 0, 16000)
		if err != nil {
			a.setBanner(false, "Gagal buka sesi: "+err.Error())
			return
		}
		a.mu.Lock()
		if a.selectedSID == sid {
			a.hasPendingTranscript = true
			a.pendingTranscript = txt
		}
		a.mu.Unlock()
		a.requestRepaint()
	}()
}

func (a *App) loadBrainFileAsync() {
	a.mu.Lock()
	brainDir := a.cfg.BrainDir()
	fname := a.brainFileNameLocked()
	a.mu.Unlock()

	go func() {
		_ = brain.EnsureInitialized(brainDir)
		raw, _ := os.ReadFile(filepath.Join(brainDir, fname))
		a.mu.Lock()
		a.hasPendingBrain = true
		a.pendingBrain = string(raw)
		a.mu.Unlock()
		a.requestRepaint()
	}()
}

func (a *App) scanDeviceAsync(showBanner bool) {
	a.mu.Lock()
	a.loadingCalibrate = true
	cfgCopy := *a.cfg
	a.mu.Unlock()
	a.requestRepaint()

	go func() {
		plan := calibrate.ScanDevice(&cfgCopy)
		a.mu.Lock()
		a.plan = plan
		a.loadingCalibrate = false
		if showBanner {
			a.calibrationLogs = nil
			a.bannerOK = true
			a.bannerMsg = "Scan harness selesai."
		}
		a.mu.Unlock()
		a.requestRepaint()
	}()
}

func (a *App) auditBloatAsync(showBanner bool) {
	a.mu.Lock()
	a.loadingBloat = true
	a.mu.Unlock()
	a.requestRepaint()

	go func() {
		entries := calibrate.AuditCBloat()
		a.mu.Lock()
		a.bloatEntries = entries
		a.loadingBloat = false
		if showBanner {
			a.bannerOK = true
			a.bannerMsg = "Audit Drive C: diperbarui."
		}
		a.mu.Unlock()
		a.requestRepaint()
	}()
}

func (a *App) brainFileNameLocked() string {
	switch a.brainFile {
	case BrainSoul:
		return "SOUL.md"
	case BrainUser:
		return "USER.md"
	default:
		return "MEMORY.md"
	}
}

func (a *App) runSweepAsync() {
	a.setBanner(true, "Menjalankan sweep lintas harness...")
	a.mu.Lock()
	cfgCopy := *a.cfg
	a.mu.Unlock()

	rep, err := lifecycle.RunSweep(&cfgCopy, false)
	if err != nil {
		a.setBanner(false, "Sweep gagal: "+err.Error())
		return
	}
	a.refreshSessionsAsync()
	msg := fmt.Sprintf("Sweep selesai: %d sesi (%d event baru), %d fakta distilled, %d quarantine, %d purge.",
		rep.IngestedSessions, rep.NewEvents, rep.DistilledFacts, rep.Quarantined, rep.Purged)
	a.setBanner(true, msg)
	if a.trayIcon != nil {
		a.trayIcon.Notify("HarnSense Sweep", msg)
	}
}

func mainWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := activeApp
	if a == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
		return r
	}
	switch message {
	case wmEraseBkgnd:
		return 1
	case wmGetMinMaxInfo:
		mmi := (*minMaxInfo)(unsafe.Pointer(lParam))
		mmi.minTrackSize.x = 840
		mmi.minTrackSize.y = 540
		return 0
	case wmSize:
		var rc gdi.WinRect
		_, _, _ = procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		a.mu.Lock()
		a.width = rc.Right - rc.Left
		a.height = rc.Bottom - rc.Top
		a.mu.Unlock()
		a.layoutEdits()
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmCommand:
		ctrlID := uint16(wParam & 0xFFFF)
		notif := uint16((wParam >> 16) & 0xFFFF)
		if ctrlID == idEdBrain && notif == enChange {
			// Live byte counter update on Brain tab
			_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmUserRefresh:
		a.applyPendingEditUpdates()
		a.layoutEdits()
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmCtlColorEd, wmCtlColorSt:
		pal := getPalette(a.darkMode)
		_, _, _ = procSetTextColor.Call(wParam, pal.ink.ColorRef())
		_, _, _ = procSetBkColor.Call(wParam, pal.surfaceAlt.ColorRef())
		if a.darkMode {
			return a.editBrush
		}
		return a.editBrushLit
	case wmMouseMove:
		a.hoverX = int32(int16(lParam & 0xFFFF))
		a.hoverY = int32(int16((lParam >> 16) & 0xFFFF))
		curHover := -1
		for i := len(a.hits) - 1; i >= 0; i-- {
			if a.hits[i].rect.Contains(a.hoverX, a.hoverY) {
				curHover = i
				break
			}
		}
		if curHover != a.lastHoverIdx {
			a.lastHoverIdx = curHover
			_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmSetCursor:
		if uint16(lParam&0xFFFF) == htClient {
			for _, hb := range a.hits {
				if hb.cursor && hb.rect.Contains(a.hoverX, a.hoverY) {
					h, _, _ := procLoadCursorW.Call(0, idcHand)
					_, _, _ = procSetCursor.Call(h)
					return 1
				}
			}
		}
	case wmLButtonDown:
		x := int32(int16(lParam & 0xFFFF))
		y := int32(int16((lParam >> 16) & 0xFFFF))
		for i := len(a.hits) - 1; i >= 0; i-- {
			if a.hits[i].rect.Contains(x, y) && a.hits[i].onClick != nil {
				a.hits[i].onClick()
				return 0
			}
		}
		return 0
	case wmMouseWheel:
		delta := int16(wParam >> 16)
		a.mu.Lock()
		a.scrollY -= int32(delta) / 3
		if a.scrollY < 0 {
			a.scrollY = 0
		}
		if a.scrollY > a.maxScrollY {
			a.scrollY = a.maxScrollY
		}
		a.mu.Unlock()
		a.layoutEdits()
		_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmPaint:
		var ps paintStruct
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		a.render(hdc)
		_, _, _ = procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmClose:
		if !a.allowExit.Load() {
			winutil.HideWindow(hwnd)
			return 0
		}
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func intersectRect(a, b gdi.WinRect) (gdi.WinRect, bool) {
	out := gdi.WinRect{
		Left:   max32(a.Left, b.Left),
		Top:    max32(a.Top, b.Top),
		Right:  min32(a.Right, b.Right),
		Bottom: min32(a.Bottom, b.Bottom),
	}
	return out, out.Right > out.Left && out.Bottom > out.Top
}

func max32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func min32(a, b int32) int32 {
	if a < b {
		return a
	}
	return b
}

func (a *App) addButton(s *gdi.Surface, x, y, w, h int32, label string, bg, fg, bdr gdi.Color, onClick func()) {
	rc := gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + h}
	fill := bg
	if rc.Contains(a.hoverX, a.hoverY) {
		fill = bg.Mix(gdi.RGB(0xFFFFFF), 0.10)
	}
	s.FillBorderedRoundRect(x, y, w, h, 8, fill, bdr)
	s.DrawText(label, rc, "Segoe UI", 13, 600, fg, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	a.hits = append(a.hits, hitBox{rect: rc, onClick: onClick, cursor: true})
}

func (a *App) addClippedButton(s *gdi.Surface, clip gdi.WinRect, x, y, w, h int32, label string, bg, fg, bdr gdi.Color, onClick func()) {
	rc := gdi.WinRect{Left: x, Top: y, Right: x + w, Bottom: y + h}
	visRC, ok := intersectRect(rc, clip)
	fill := bg
	if ok && visRC.Contains(a.hoverX, a.hoverY) {
		fill = bg.Mix(gdi.RGB(0xFFFFFF), 0.10)
	}
	s.FillBorderedRoundRect(x, y, w, h, 8, fill, bdr)
	s.DrawText(label, rc, "Segoe UI", 13, 600, fg, gdi.DTCenter|gdi.DTVCenter|gdi.DTSingleLine)
	if ok {
		a.hits = append(a.hits, hitBox{rect: visRC, onClick: onClick, cursor: true})
	}
}

func (a *App) render(hdc uintptr) {
	a.mu.Lock()
	w := a.width
	h := a.height
	dark := a.darkMode
	tab := a.tab
	bannerOK := a.bannerOK
	bannerMsg := a.bannerMsg
	a.mu.Unlock()

	if w <= 0 || h <= 0 {
		return
	}
	pal := getPalette(dark)
	s := a.surf
	s.EnsureSize(hdc, w, h)
	a.hits = a.hits[:0]

	s.FillRect(0, 0, w, h, pal.bg)

	if a.logoImg != 0 {
		s.DrawImage(a.logoImg, 22, 16, 34, 34)
	}
	s.DrawText("HarnSense", gdi.WinRect{Left: 64, Top: 14, Right: 200, Bottom: 38}, "Segoe UI", 20, 700, pal.accent, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText("v"+config.Version+" by Lustresense", gdi.WinRect{Left: 64, Top: 38, Right: 220, Bottom: 54}, "Segoe UI", 11, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine)

	tabs := []struct {
		t ActiveTab
		l string
		w int32
	}{
		{TabCalibrate, "Calibrate", 88},
		{TabSessions, "Sessions", 86},
		{TabBrain, "Hermes Brain", 112},
		{TabSystem, "System", 80},
	}
	tx := int32(236)
	for _, tb := range tabs {
		active := tab == tb.t
		bg := pal.surface
		fg := pal.ink
		if active {
			bg = pal.accent
			fg = gdi.RGB(0xFFFFFF)
		}
		targetTab := tb.t
		a.addButton(s, tx, 18, tb.w, 32, tb.l, bg, fg, pal.border, func() {
			a.mu.Lock()
			a.tab = targetTab
			a.scrollY = 0
			a.mu.Unlock()
			a.layoutEdits()
			a.requestRepaint()
			if targetTab == TabSessions {
				a.refreshSessionsAsync()
			} else if targetTab == TabBrain {
				a.loadBrainFileAsync()
			} else if targetTab == TabSystem {
				a.auditBloatAsync(false)
			}
		})
		tx += tb.w + 8
	}

	themeLabel := "Light"
	if !dark {
		themeLabel = "Dark"
	}
	a.addButton(s, w-164, 18, 64, 32, themeLabel, pal.surface, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.darkMode = !a.darkMode
		nd := a.darkMode
		a.mu.Unlock()
		winutil.ApplyWindowChrome(a.hwnd, nd)
		a.requestRepaint()
	})
	a.addButton(s, w-92, 18, 70, 32, "Ke Tray", pal.surface, pal.muted, pal.border, func() {
		winutil.HideWindow(a.hwnd)
	})

	contentTop := int32(68)
	if bannerMsg != "" {
		bdr := pal.green
		if !bannerOK {
			bdr = pal.red
		}
		s.FillBorderedRoundRect(22, contentTop, w-44, 34, 8, pal.surface, bdr)
		s.DrawText(bannerMsg, gdi.WinRect{Left: 34, Top: contentTop, Right: w - 104, Bottom: contentTop + 34}, "Segoe UI", 12, 500, pal.ink, gdi.DTLeft|gdi.DTVCenter|gdi.DTSingleLine|gdi.DTEndEllipsis)
		a.addButton(s, w-90, contentTop+4, 60, 26, "Tutup", pal.surfaceAlt, pal.muted, pal.border, func() {
			a.mu.Lock()
			a.bannerMsg = ""
			a.mu.Unlock()
			a.layoutEdits()
			a.requestRepaint()
		})
		contentTop += 44
	}

	switch tab {
	case TabCalibrate:
		a.renderCalibrate(s, pal, contentTop, w, h)
	case TabSessions:
		a.renderSessions(s, pal, contentTop, w, h)
	case TabBrain:
		a.renderBrain(s, pal, contentTop, w, h)
	case TabSystem:
		a.renderSystem(s, pal, contentTop, w, h)
	}

	s.Blit(hdc)
}

func (a *App) renderCalibrate(s *gdi.Surface, pal palette, top, width, height int32) {
	a.mu.Lock()
	plan := a.plan
	loading := a.loadingCalibrate
	scrollY := a.scrollY
	logs := append([]setup.StepLog(nil), a.calibrationLogs...)
	a.mu.Unlock()

	clip := gdi.WinRect{Left: 0, Top: top, Right: width, Bottom: height}
	s.SetClip(clip)
	defer s.ResetClip()

	y := top - scrollY + 4
	w := width - 44

	s.DrawText("Calibrate Device & Preferensi Junction", gdi.WinRect{Left: 24, Top: y, Right: width - 140, Bottom: y + 24}, "Segoe UI", 18, 700, pal.ink, gdi.DTLeft|gdi.DTSingleLine)
	sub := "Deteksi otomatis semua harness, pindah ke drive non-C via Junction/Env-Var, lalu pasang hooks + MCP sekali klik."
	if loading {
		sub = "Memindai harness & folder di background..."
	}
	s.DrawText(sub, gdi.WinRect{Left: 24, Top: y + 24, Right: width - 140, Bottom: y + 42}, "Segoe UI", 12, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine)

	a.addClippedButton(s, clip, width-126, y+4, 102, 32, "Scan Ulang", pal.surfaceAlt, pal.ink, pal.border, func() {
		a.scanDeviceAsync(true)
	})
	y += 54

	// DataDir Card
	s.FillBorderedRoundRect(22, y, w, 58, 12, pal.surface, pal.border)
	s.DrawText("Folder Pusat (Non-C):", gdi.WinRect{Left: 36, Top: y + 8, Right: 200, Bottom: y + 28}, "Segoe UI", 13, 600, pal.ink, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText(plan.DataDir, gdi.WinRect{Left: 36, Top: y + 28, Right: 420, Bottom: y + 48}, "Consolas", 13, 400, pal.cyan, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
	a.addClippedButton(s, clip, 430, y+14, 112, 30, "Pilih Folder", pal.surfaceAlt, pal.ink, pal.border, func() {
		go func() {
			if dir, ok := winutil.PickFolder(a.hwnd, "Pilih Folder Pusat Data HarnSense (Non-C)"); ok && dir != "" {
				a.mu.Lock()
				a.cfg.DataDir = dir
				a.plan.DataDir = dir
				a.mu.Unlock()
				a.setBanner(true, "Folder Pusat diubah ke "+dir)
				a.scanDeviceAsync(false)
			}
		}()
	})

	swLbl := "[ ] Sweep 30m"
	if plan.InstallSweepTask {
		swLbl = "[x] Sweep 30m"
	}
	a.addClippedButton(s, clip, 554, y+14, 118, 30, swLbl, pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.plan.InstallSweepTask = !a.plan.InstallSweepTask
		a.mu.Unlock()
		a.requestRepaint()
	})

	trLbl := "[ ] Auto-start Tray"
	if plan.EnableTrayAutostart {
		trLbl = "[x] Auto-start Tray"
	}
	a.addClippedButton(s, clip, 682, y+14, 146, 30, trLbl, pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.plan.EnableTrayAutostart = !a.plan.EnableTrayAutostart
		a.mu.Unlock()
		a.requestRepaint()
	})
	y += 70

	for i := range plan.Harnesses {
		idx := i
		h := plan.Harnesses[idx]
		s.FillBorderedRoundRect(22, y, w, 68, 12, pal.surface, pal.border)

		dotCol := pal.muted
		stTxt := "Tidak terdeteksi"
		if h.Installed {
			if h.ProcessRunning {
				dotCol = pal.red
				stTxt = "Sedang aktif (tutup dulu)"
			} else if h.IsJunctionOrLink {
				dotCol = pal.green
				stTxt = "Sudah Junction"
			} else if h.EnvVarValue != "" {
				dotCol = pal.green
				stTxt = "Sudah Env Var"
			} else {
				dotCol = pal.amber
				stTxt = fmt.Sprintf("Fisik di C: (%.1f MB)", float64(h.SizeBytesOnC)/(1024*1024))
			}
		}

		s.FillDot(36, y+15, 9, dotCol)
		s.DrawText(h.DisplayName, gdi.WinRect{Left: 52, Top: y + 10, Right: 260, Bottom: y + 30}, "Segoe UI", 14, 700, pal.ink, gdi.DTLeft|gdi.DTSingleLine)
		s.DrawText("• "+stTxt, gdi.WinRect{Left: 250, Top: y + 11, Right: 520, Bottom: y + 30}, "Segoe UI", 12, 600, dotCol, gdi.DTLeft|gdi.DTSingleLine)

		subLine := "Asal: " + h.DefaultHomePath
		if h.CurrentTarget != "" {
			subLine += "  ->  " + h.CurrentTarget
		} else if h.Action == calibrate.ActionMoveAndJunction || h.Action == calibrate.ActionMoveAndEnvVar {
			subLine += "  ->  " + h.DesiredTargetDir
		}
		s.DrawText(subLine, gdi.WinRect{Left: 36, Top: y + 38, Right: width - 450, Bottom: y + 56}, "Consolas", 11, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)

		a.addClippedButton(s, clip, width-210, y+18, 174, 32, h.Action.Label(), pal.surfaceAlt, pal.ink, pal.border, func() {
			a.mu.Lock()
			if idx < len(a.plan.Harnesses) {
				hp := &a.plan.Harnesses[idx]
				hp.Action = hp.Action.Next(hp.IsJunctionOrLink || hp.EnvVarValue != "", hp.EnvVarName != "")
			}
			a.mu.Unlock()
			a.requestRepaint()
		})

		rightBtnX := width - 210
		if h.SupportsHooks && h.Action != calibrate.ActionSkip {
			rightBtnX -= 118
			hkLbl := "[ ] Hooks+MCP"
			hkCol := pal.muted
			if h.InstallHooksMCP {
				hkLbl = "[x] Hooks+MCP"
				hkCol = pal.green
			}
			a.addClippedButton(s, clip, rightBtnX, y+18, 110, 32, hkLbl, pal.surfaceAlt, hkCol, pal.border, func() {
				a.mu.Lock()
				if idx < len(a.plan.Harnesses) {
					a.plan.Harnesses[idx].InstallHooksMCP = !a.plan.Harnesses[idx].InstallHooksMCP
				}
				a.mu.Unlock()
				a.requestRepaint()
			})
		}

		if h.Action == calibrate.ActionMoveAndJunction || h.Action == calibrate.ActionMoveAndEnvVar {
			rightBtnX -= 104
			a.addClippedButton(s, clip, rightBtnX, y+18, 96, 32, "Ubah Target", pal.surfaceAlt, pal.cyan, pal.border, func() {
				go func() {
					if dir, ok := winutil.PickFolder(a.hwnd, "Pilih Folder Target Non-C untuk "+h.DisplayName); ok && dir != "" {
						a.mu.Lock()
						if idx < len(a.plan.Harnesses) {
							a.plan.Harnesses[idx].DesiredTargetDir = dir
						}
						a.mu.Unlock()
						a.setBanner(true, "Target "+h.DisplayName+" diubah ke "+dir)
					}
				}()
			})
		}

		y += 78
	}

	a.addClippedButton(s, clip, 22, y+4, 186, 36, "Preview Plan (Dry-Run)", pal.surfaceAlt, pal.ink, pal.border, func() {
		a.setBanner(true, "Menjalankan preview dry-run...")
		a.mu.Lock()
		planSnap := *a.plan
		planSnap.Harnesses = append([]calibrate.HarnessProbe(nil), a.plan.Harnesses...)
		a.mu.Unlock()
		go func() {
			resLogs, err := calibrate.ApplyCalibration(&planSnap, true)
			if err != nil {
				a.setBanner(false, "Dry-run error: "+err.Error())
				return
			}
			a.mu.Lock()
			a.calibrationLogs = resLogs
			a.mu.Unlock()
			a.setBanner(true, "Dry-run selesai. Periksa log di bawah sebelum klik Apply.")
		}()
	})
	a.addClippedButton(s, clip, 220, y+4, 174, 36, "Apply Calibration", pal.accent, gdi.RGB(0xFFFFFF), pal.accent, func() {
		a.setBanner(true, "Menerapkan kalibrasi, hooks, dan MCP...")
		a.mu.Lock()
		planSnap := *a.plan
		planSnap.Harnesses = append([]calibrate.HarnessProbe(nil), a.plan.Harnesses...)
		a.mu.Unlock()
		go func() {
			resLogs, err := calibrate.ApplyCalibration(&planSnap, false)
			if err != nil {
				a.setBanner(false, "Calibration error: "+err.Error())
				return
			}
			if loaded, lerr := config.Load(planSnap.DataDir); lerr == nil {
				a.mu.Lock()
				a.cfg = loaded
				a.mu.Unlock()
			}
			a.mu.Lock()
			a.calibrationLogs = resLogs
			a.mu.Unlock()
			a.setBanner(true, "Kalibrasi selesai! Jalur penyimpanan, hooks, dan MCP siap dipakai.")
			a.scanDeviceAsync(false)
			a.refreshSessionsAsync()
		}()
	})
	y += 52

	if len(logs) > 0 {
		boxH := int32(36 + len(logs)*22)
		s.FillBorderedRoundRect(22, y, w, boxH, 12, pal.surface, pal.border)
		s.DrawText("Log Hasil Kalibrasi", gdi.WinRect{Left: 36, Top: y + 10, Right: 300, Bottom: y + 28}, "Segoe UI", 13, 700, pal.ink, gdi.DTLeft|gdi.DTSingleLine)
		ly := y + 32
		for _, l := range logs {
			col := pal.muted
			switch l.Status {
			case "OK":
				col = pal.green
			case "DRY_RUN":
				col = pal.accent
			case "BLOCKED", "ERROR":
				col = pal.red
			}
			s.DrawText("["+l.Status+"]", gdi.WinRect{Left: 36, Top: ly, Right: 120, Bottom: ly + 20}, "Consolas", 11, 700, col, gdi.DTLeft|gdi.DTSingleLine)
			s.DrawText(l.Target+": "+l.Detail, gdi.WinRect{Left: 122, Top: ly, Right: width - 36, Bottom: ly + 20}, "Segoe UI", 12, 400, pal.ink, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			ly += 22
		}
		y += boxH + 16
	}

	totalH := (y + scrollY) - top + 20
	a.mu.Lock()
	if totalH > height-top {
		a.maxScrollY = totalH - (height - top)
	} else {
		a.maxScrollY = 0
	}
	a.mu.Unlock()
}

func (a *App) renderSessions(s *gdi.Surface, pal palette, top, width, height int32) {
	a.mu.Lock()
	stats := a.dbStats
	szMB := a.dbSizeMB
	loading := a.loadingSessions
	tIdx := a.topicIdx
	hIdx := a.harnessIdx
	selSID := a.selectedSID
	scrollY := a.scrollY
	hits := append([]db.SearchHit(nil), a.searchHits...)
	sessions := append([]db.SessionSummary(nil), a.sessions...)
	a.mu.Unlock()

	w := width - 44
	s.FillBorderedRoundRect(22, top, w, 88, 12, pal.surface, pal.border)

	var sCnt, eCnt int64
	if stats != nil {
		sCnt, eCnt = stats.Sessions, stats.Events
	}
	statsTxt := fmt.Sprintf("%d sesi  •  %d events  •  hub.db %.2f MB", sCnt, eCnt, szMB)
	if loading {
		statsTxt += "  (memuat...)"
	}
	s.DrawText(statsTxt, gdi.WinRect{Left: 36, Top: top + 10, Right: 560, Bottom: top + 30}, "Segoe UI", 12, 500, pal.muted, gdi.DTLeft|gdi.DTSingleLine)

	a.addButton(s, width-164, top+8, 130, 28, "Sweep Sekarang", pal.green, gdi.RGB(0xFFFFFF), pal.green, func() {
		go a.runSweepAsync()
	})

	// Search controls (edSearch at x=34..294)
	a.addButton(s, 304, top+45, 58, 30, "Cari", pal.accent, gdi.RGB(0xFFFFFF), pal.accent, func() {
		a.runSearchAsync(getEditText(a.edSearch))
	})
	a.addButton(s, 370, top+45, 58, 30, "Reset", pal.surfaceAlt, pal.muted, pal.border, func() {
		a.mu.Lock()
		a.clearSearchInput = true
		a.topicIdx = 0
		a.harnessIdx = 0
		a.searchHits = nil
		a.scrollY = 0
		a.mu.Unlock()
		a.refreshSessionsAsync()
	})
	a.addButton(s, 436, top+45, 136, 30, "Topik: "+topicList[tIdx], pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.topicIdx = (a.topicIdx + 1) % len(topicList)
		a.scrollY = 0
		a.mu.Unlock()
		a.runSearchAsync(getEditText(a.edSearch))
	})
	a.addButton(s, 580, top+45, 148, 30, "Harness: "+harnList[hIdx], pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.harnessIdx = (a.harnessIdx + 1) % len(harnList)
		a.scrollY = 0
		a.mu.Unlock()
		a.runSearchAsync(getEditText(a.edSearch))
	})

	paneTop := top + 98
	paneH := height - paneTop - 16
	leftW := int32(float64(w) * 0.38)
	if leftW < 250 {
		leftW = 250
	}
	s.FillBorderedRoundRect(22, paneTop, leftW, paneH, 12, pal.surface, pal.border)

	rx := 22 + leftW + 12
	rw := width - rx - 22
	s.FillBorderedRoundRect(rx, paneTop, rw, paneH, 12, pal.surface, pal.border)

	if selSID != "" {
		s.DrawText("Tag manual:", gdi.WinRect{Left: rx + 12, Top: paneTop + 12, Right: rx + 98, Bottom: paneTop + 32}, "Segoe UI", 12, 500, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
		a.addButton(s, rx+230, paneTop+8, 80, 28, "Lock Tag", pal.surfaceAlt, pal.ink, pal.border, func() {
			tag := strings.TrimSpace(getEditText(a.edTag))
			if tag == "" {
				return
			}
			a.mu.Lock()
			dbPath := a.cfg.DBPath()
			sid := a.selectedSID
			a.mu.Unlock()
			go func() {
				if hub, err := db.Open(dbPath); err == nil {
					_ = hub.SetSessionTopic(sid, tag, 1.0, "manual", true)
					hub.Close()
					a.mu.Lock()
					a.clearTagInput = true
					a.mu.Unlock()
					a.setBanner(true, "Tag topik #"+tag+" dikunci.")
					a.refreshSessionsAsync()
					a.loadTranscriptAsync(sid)
				}
			}()
		})
		a.addButton(s, rx+rw-168, paneTop+8, 156, 28, "Drain & Quarantine", pal.surfaceAlt, pal.amber, pal.border, func() {
			a.mu.Lock()
			cfgCopy := *a.cfg
			sid := a.selectedSID
			a.mu.Unlock()
			go func() {
				msg, err := lifecycle.DrainNow(&cfgCopy, sid)
				if err != nil {
					a.setBanner(false, "Drain error: "+err.Error())
					return
				}
				a.setBanner(true, msg)
				a.refreshSessionsAsync()
			}()
		})
	}

	listClip := gdi.WinRect{Left: 26, Top: paneTop + 6, Right: 22 + leftW - 4, Bottom: paneTop + paneH - 6}
	s.SetClip(listClip)
	defer s.ResetClip()

	ly := paneTop + 10 - scrollY
	if len(hits) > 0 {
		for _, h := range hits {
			hit := h
			bg := pal.surfaceAlt
			fg := pal.ink
			if selSID == hit.SessionID {
				bg = pal.accent
				fg = gdi.RGB(0xFFFFFF)
			}
			rc := gdi.WinRect{Left: 30, Top: ly, Right: 22 + leftW - 8, Bottom: ly + 50}
			if visRC, ok := intersectRect(rc, listClip); ok {
				s.FillBorderedRoundRect(rc.Left, rc.Top, rc.Right-rc.Left, 50, 8, bg, pal.border)
				title := hit.Title
				if title == "" {
					title = "(tanpa judul)"
				}
				s.DrawText(fmt.Sprintf("[%s] %s", hit.Harness, title), gdi.WinRect{Left: rc.Left + 8, Top: ly + 6, Right: rc.Right - 8, Bottom: ly + 24}, "Segoe UI", 12, 700, fg, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				s.DrawText(strings.ReplaceAll(hit.Snippet, "\n", " "), gdi.WinRect{Left: rc.Left + 8, Top: ly + 26, Right: rc.Right - 8, Bottom: ly + 44}, "Segoe UI", 11, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				a.hits = append(a.hits, hitBox{rect: visRC, cursor: true, onClick: func() { a.loadTranscriptAsync(hit.SessionID) }})
			}
			ly += 56
		}
	} else if len(sessions) == 0 {
		msg := "Belum ada sesi di hub.db.\nKlik Sweep Sekarang di atas."
		if loading {
			msg = "Memuat daftar sesi dari hub.db..."
		}
		s.DrawText(msg, gdi.WinRect{Left: 34, Top: paneTop + 20, Right: 22 + leftW - 14, Bottom: paneTop + 90}, "Segoe UI", 12, 400, pal.muted, gdi.DTLeft|gdi.DTWordBreak)
	} else {
		for _, sess := range sessions {
			ss := sess
			bg := pal.surfaceAlt
			fg := pal.ink
			subFg := pal.muted
			if selSID == ss.ID {
				bg = pal.accent
				fg = gdi.RGB(0xFFFFFF)
				subFg = gdi.RGB(0xFFF3E0)
			}
			rc := gdi.WinRect{Left: 30, Top: ly, Right: 22 + leftW - 8, Bottom: ly + 48}
			if visRC, ok := intersectRect(rc, listClip); ok {
				s.FillBorderedRoundRect(rc.Left, rc.Top, rc.Right-rc.Left, 48, 8, bg, pal.border)
				title := ss.Title
				if title == "" {
					title = "(untitled)"
				}
				topics := "general"
				if len(ss.Topics) > 0 {
					topics = strings.Join(ss.Topics, ",")
				}
				s.DrawText(title, gdi.WinRect{Left: rc.Left + 8, Top: ly + 6, Right: rc.Right - 8, Bottom: ly + 24}, "Segoe UI", 12, 700, fg, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				s.DrawText(fmt.Sprintf("%s • #%s • %d ev • %s", ss.Harness, topics, ss.EventCount, ss.State), gdi.WinRect{Left: rc.Left + 8, Top: ly + 25, Right: rc.Right - 8, Bottom: ly + 42}, "Segoe UI", 11, 400, subFg, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
				a.hits = append(a.hits, hitBox{rect: visRC, cursor: true, onClick: func() { a.loadTranscriptAsync(ss.ID) }})
			}
			ly += 54
		}
	}

	totalH := (ly + scrollY) - paneTop
	a.mu.Lock()
	if totalH > paneH {
		a.maxScrollY = totalH - paneH + 12
	} else {
		a.maxScrollY = 0
	}
	a.mu.Unlock()
}

func (a *App) renderBrain(s *gdi.Surface, pal palette, top, width, _ int32) {
	a.mu.Lock()
	bfCur := a.brainFile
	qScope := a.quickScope
	a.mu.Unlock()

	w := width - 44
	files := []struct {
		bf BrainFile
		l  string
		w  int32
	}{
		{BrainSoul, "SOUL.md (Manual)", 138},
		{BrainUser, "USER.md", 86},
		{BrainMemory, "MEMORY.md", 104},
	}
	bx := int32(22)
	for _, f := range files {
		active := bfCur == f.bf
		bg := pal.surface
		fg := pal.ink
		if active {
			bg = pal.accent
			fg = gdi.RGB(0xFFFFFF)
		}
		target := f.bf
		a.addButton(s, bx, top+4, f.w, 32, f.l, bg, fg, pal.border, func() {
			a.mu.Lock()
			a.brainFile = target
			a.mu.Unlock()
			a.loadBrainFileAsync()
			a.requestRepaint()
		})
		bx += f.w + 8
	}

	curBytes := len(getEditText(a.edBrain))
	capBytes := brain.MaxMemoryBytes
	if bfCur == BrainSoul {
		capBytes = brain.MaxSoulBytes
	} else if bfCur == BrainUser {
		capBytes = brain.MaxUserBytes
	}
	capCol := pal.muted
	if curBytes > capBytes {
		capCol = pal.red
	}
	s.DrawText(fmt.Sprintf("%d / %d bytes", curBytes, capBytes), gdi.WinRect{Left: width - 330, Top: top + 10, Right: width - 190, Bottom: top + 30}, "Consolas", 12, 600, capCol, gdi.DTRight|gdi.DTSingleLine)

	a.addButton(s, width-182, top+4, 160, 32, "Simpan & Git Commit", pal.green, gdi.RGB(0xFFFFFF), pal.green, func() {
		txt := getEditText(a.edBrain)
		a.mu.Lock()
		brainDir := a.cfg.BrainDir()
		fname := a.brainFileNameLocked()
		a.mu.Unlock()
		go func() {
			if err := brain.SaveManualFile(brainDir, fname, txt); err != nil {
				a.setBanner(false, "Gagal simpan: "+err.Error())
				return
			}
			a.setBanner(true, fname+" tersimpan & di-commit ke git lokal.")
		}()
	})

	s.FillBorderedRoundRect(22, top+44, w, 48, 10, pal.surface, pal.border)
	s.DrawText("Catat Fakta Cepat:", gdi.WinRect{Left: 34, Top: top + 58, Right: 155, Bottom: top + 78}, "Segoe UI", 12, 600, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
	a.addButton(s, width-218, top+53, 86, 30, qScope, pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		if a.quickScope == "memory" {
			a.quickScope = "user"
		} else {
			a.quickScope = "memory"
		}
		a.mu.Unlock()
		a.requestRepaint()
	})
	a.addButton(s, width-122, top+53, 88, 30, "Tambah", pal.accent, gdi.RGB(0xFFFFFF), pal.accent, func() {
		fact := strings.TrimSpace(getEditText(a.edQuickFact))
		if fact == "" {
			return
		}
		a.mu.Lock()
		brainDir := a.cfg.BrainDir()
		scope := a.quickScope
		a.mu.Unlock()
		go func() {
			msg, err := brain.ApplyFactMutation(brainDir, scope, fact, "add")
			if err != nil {
				a.setBanner(false, err.Error())
				return
			}
			a.mu.Lock()
			a.clearQuickFact = true
			a.mu.Unlock()
			a.loadBrainFileAsync()
			a.setBanner(true, msg)
		}()
	})
}

func (a *App) renderSystem(s *gdi.Surface, pal palette, top, width, height int32) {
	a.mu.Lock()
	cfgSnap := *a.cfg
	loading := a.loadingBloat
	scrollY := a.scrollY
	bloat := append([]calibrate.BloatEntry(nil), a.bloatEntries...)
	a.mu.Unlock()

	clip := gdi.WinRect{Left: 0, Top: top, Right: width, Bottom: height}
	s.SetClip(clip)
	defer s.ResetClip()

	y := top - scrollY + 4
	w := width - 44

	s.FillBorderedRoundRect(22, y, w, 162, 12, pal.surface, pal.border)
	s.DrawText("Pengaturan Safe Drain & Distiller", gdi.WinRect{Left: 36, Top: y + 12, Right: 400, Bottom: y + 34}, "Segoe UI", 15, 700, pal.ink, gdi.DTLeft|gdi.DTSingleLine)

	adLbl := "[ ] Auto-Drain"
	if cfgSnap.Lifecycle.AutoDrainEnabled {
		adLbl = "[x] Auto-Drain"
	}
	a.addClippedButton(s, clip, 36, y+44, 128, 32, adLbl, pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		a.cfg.Lifecycle.AutoDrainEnabled = !a.cfg.Lifecycle.AutoDrainEnabled
		a.mu.Unlock()
		a.requestRepaint()
	})
	a.addClippedButton(s, clip, 174, y+44, 134, 32, "Cooldown: "+strconv.FormatUint(cfgSnap.Lifecycle.CooldownHours, 10)+" jam", pal.surfaceAlt, pal.ink, pal.border, func() {
		opts := []uint64{12, 24, 48, 72, 168}
		a.mu.Lock()
		next := opts[0]
		for i, v := range opts {
			if v == a.cfg.Lifecycle.CooldownHours {
				next = opts[(i+1)%len(opts)]
				break
			}
		}
		a.cfg.Lifecycle.CooldownHours = next
		a.mu.Unlock()
		a.requestRepaint()
	})
	a.addClippedButton(s, clip, 318, y+44, 196, 32, "Mode: "+cfgSnap.Distiller.Mode, pal.surfaceAlt, pal.ink, pal.border, func() {
		a.mu.Lock()
		if a.cfg.Distiller.Mode == "rule_based" {
			a.cfg.Distiller.Mode = "openai_compatible"
		} else {
			a.cfg.Distiller.Mode = "rule_based"
		}
		a.mu.Unlock()
		a.requestRepaint()
	})
	a.addClippedButton(s, clip, width-186, y+44, 150, 32, "Simpan config.toml", pal.green, gdi.RGB(0xFFFFFF), pal.green, func() {
		qStr := strings.TrimSpace(getEditText(a.edQuarantine))
		urlStr := strings.TrimSpace(getEditText(a.edRouterURL))
		modStr := strings.TrimSpace(getEditText(a.edRouterMod))
		a.mu.Lock()
		if v, err := strconv.ParseUint(qStr, 10, 64); err == nil && v > 0 {
			a.cfg.Lifecycle.QuarantineDays = v
		}
		a.cfg.Distiller.BaseURL = urlStr
		a.cfg.Distiller.Model = modStr
		cCopy := *a.cfg
		a.mu.Unlock()
		go func() {
			if err := cCopy.Save(); err != nil {
				a.setBanner(false, "Gagal simpan config.toml: "+err.Error())
				return
			}
			a.setBanner(true, "Tersimpan ke "+cCopy.ConfigPath())
		}()
	})

	// Labels for the 3 native EDIT inputs (Quarantine days, 9Router URL, Model)
	s.DrawText("Quarantine (hari):", gdi.WinRect{Left: 36, Top: y + 114, Right: 148, Bottom: y + 136}, "Segoe UI", 12, 500, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText("9Router URL:", gdi.WinRect{Left: 222, Top: y + 114, Right: 312, Bottom: y + 136}, "Segoe UI", 12, 500, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
	s.DrawText("Model:", gdi.WinRect{Left: 568, Top: y + 114, Right: 616, Bottom: y + 136}, "Segoe UI", 12, 500, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
	y += 176

	rowCnt := len(bloat)
	if rowCnt == 0 {
		rowCnt = 1
	}
	cardH := int32(62 + rowCnt*34)
	s.FillBorderedRoundRect(22, y, w, cardH, 12, pal.surface, pal.border)
	s.DrawText("Audit Bloat Fisik di Drive C: (Read-Only)", gdi.WinRect{Left: 36, Top: y + 14, Right: 480, Bottom: y + 36}, "Segoe UI", 15, 700, pal.ink, gdi.DTLeft|gdi.DTSingleLine)
	a.addClippedButton(s, clip, width-142, y+10, 108, 30, "Scan C: Lagi", pal.surfaceAlt, pal.ink, pal.border, func() {
		a.auditBloatAsync(true)
	})

	by := y + 50
	if loading && len(bloat) == 0 {
		s.DrawText("Memindai folder AI di Drive C: di background...", gdi.WinRect{Left: 36, Top: by, Right: width - 40, Bottom: by + 24}, "Segoe UI", 13, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine)
	} else if len(bloat) == 0 {
		s.DrawText("Drive C: bersih dari folder/file AI besar (>= 10 MB).", gdi.WinRect{Left: 36, Top: by, Right: width - 40, Bottom: by + 24}, "Segoe UI", 13, 500, pal.green, gdi.DTLeft|gdi.DTSingleLine)
	} else {
		for _, be := range bloat {
			entry := be
			s.DrawText(fmt.Sprintf("%6.1f MB", entry.SizeMB), gdi.WinRect{Left: 36, Top: by + 4, Right: 120, Bottom: by + 26}, "Consolas", 12, 700, pal.amber, gdi.DTLeft|gdi.DTSingleLine)
			s.DrawText(entry.Label, gdi.WinRect{Left: 128, Top: by + 4, Right: 340, Bottom: by + 26}, "Segoe UI", 13, 600, pal.ink, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			s.DrawText(entry.Path, gdi.WinRect{Left: 348, Top: by + 5, Right: width - 154, Bottom: by + 26}, "Consolas", 11, 400, pal.muted, gdi.DTLeft|gdi.DTSingleLine|gdi.DTEndEllipsis)
			a.addClippedButton(s, clip, width-146, by, 112, 26, "Buka Explorer", pal.surfaceAlt, pal.ink, pal.border, func() {
				proc.OpenInExplorer(entry.Path)
			})
			by += 34
		}
	}

	totalH := (y + cardH + scrollY) - top + 20
	a.mu.Lock()
	if totalH > height-top {
		a.maxScrollY = totalH - (height - top)
	} else {
		a.maxScrollY = 0
	}
	a.mu.Unlock()
}
