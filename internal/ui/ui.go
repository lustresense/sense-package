package ui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/png"
	"strings"
	"sync"
	"time"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/lustresense/mcpsense/internal/backend"
	"github.com/lustresense/mcpsense/internal/config"
	"github.com/lustresense/mcpsense/internal/discovery"
	"github.com/lustresense/mcpsense/internal/winutil"
)

type C = layout.Context
type D = layout.Dimensions

var (
	colShell      = rgb(0x0D1212)
	colHeader     = rgb(0x121817)
	colCard       = rgb(0x161D1C)
	colCardElev   = rgb(0x1D2624)
	colHero       = rgb(0x172A23)
	colHeroWarn   = rgb(0x2B2212)
	colHeroLock   = rgb(0x2B1517)
	colInset      = rgb(0x090E0D)
	colBorder     = rgb(0x2A3532)
	colBorderStr  = rgb(0x364440)
	colTextPri    = rgb(0xF3F5F4)
	colTextSec    = rgb(0xA4B0AA)
	colTextMuted  = rgb(0x707C76)
	colOK         = rgb(0x4ADE80)
	colOKBg       = rgb(0x142A1E)
	colOKBdr      = rgb(0x28563A)
	colWarn       = rgb(0xFBBF24)
	colWarnBg     = rgb(0x2C2311)
	colWarnBdr    = rgb(0x634A19)
	colDanger     = rgb(0xF87171)
	colDangerBg   = rgb(0x2D1619)
	colDangerBdr  = rgb(0x65292E)
	colAccent     = rgb(0x7DD3FC)
	colOverlayBg  = color.NRGBA{R: 0, G: 0, B: 0, A: 185}
)

func rgb(h uint32) color.NRGBA {
	return color.NRGBA{R: uint8(h >> 16), G: uint8(h >> 8), B: uint8(h), A: 255}
}

type viewID string

const (
	viewOverview viewID = "overview"
	viewMatrix   viewID = "matrix"
	viewTunnel   viewID = "tunnel"
	viewLogs     viewID = "logs"
)

type modalKind string

const (
	modalNone      modalKind = ""
	modalInspect   modalKind = "inspect"
	modalUninstall modalKind = "uninstall"
	modalConfig    modalKind = "config"
	modalHub       modalKind = "hub"
)

type App struct {
	th      *material.Theme
	be      *backend.Backend
	logoOp  paint.ImageOp
	hasLogo bool

	onHide  func()
	onDrag  func()
	onToast func(string)

	mu   sync.Mutex
	snap backend.LiveSnapshot

	view      viewID
	extFilter string
	logsTab   string
	logMCP    string
	logLevel  string

	modalKind   modalKind
	modalMCPID  string
	delFolderCB widget.Bool

	staged map[string]*bool // "mcpID::harnessID" -> nil|true|false

	toastMsg   string
	toastTone  color.NRGBA
	toastUntil time.Time

	// Reusable widgets
	searchEd   widget.Editor
	listMain   widget.List
	listModal  widget.List
	clicks     map[string]*widget.Clickable
	dragTag    int
	lastSnapFn func()
}

func New(be *backend.Backend, logoPNG []byte, onHide, onDrag, onSnap func()) *App {
	th := material.NewTheme()
	// Use explicit Go font collection once (lightweight)
	_ = gofont.Collection
	th.Palette.Bg = colShell
	th.Palette.Fg = colTextPri
	th.Palette.ContrastBg = colOK
	th.Palette.ContrastFg = rgb(0x052E16)

	a := &App{
		th:         th,
		be:         be,
		onHide:     onHide,
		onDrag:     onDrag,
		lastSnapFn: onSnap,
		view:       viewOverview,
		extFilter:  "all",
		logsTab:    "logs",
		logMCP:     "figcraft-gatekeeper",
		logLevel:   "ALL",
		staged:     map[string]*bool{},
		clicks:     map[string]*widget.Clickable{},
	}
	a.searchEd.SingleLine = true
	a.listMain.Axis = layout.Vertical
	a.listModal.Axis = layout.Vertical

	if len(logoPNG) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(logoPNG)); err == nil {
			a.logoOp = paint.NewImageOp(img)
			a.hasLogo = true
		}
	}
	return a
}

func (a *App) SetSnapshot(s backend.LiveSnapshot) {
	a.mu.Lock()
	a.snap = s
	a.mu.Unlock()
}

func (a *App) Snapshot() backend.LiveSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.snap
}

func (a *App) Toast(msg string, col color.NRGBA) {
	a.mu.Lock()
	a.toastMsg = msg
	a.toastTone = col
	a.toastUntil = time.Now().Add(2600 * time.Millisecond)
	a.mu.Unlock()
}

func (a *App) btn(id string) *widget.Clickable {
	c, ok := a.clicks[id]
	if !ok {
		c = &widget.Clickable{}
		a.clicks[id] = c
	}
	return c
}

func (a *App) runAsync(fn func() (string, color.NRGBA), refresh func()) {
	go func() {
		msg, col := fn()
		if msg != "" {
			a.Toast(msg, col)
		}
		if refresh != nil {
			refresh()
		}
	}()
}

func (a *App) Layout(gtx C, refresh func()) D {
		// Escape closes active modal, or cleanly exits UI (daemon keeps running)
		for {
			ev, ok := gtx.Event(key.Filter{Name: key.NameEscape})
			if !ok {
				break
			}
			if ke, ok := ev.(key.Event); ok && ke.State == key.Press {
				if a.modalKind != modalNone {
					a.modalKind = modalNone
				} else if a.onHide != nil {
					a.onHide()
				}
			}
		}

	// Process click events up front before laying out
	a.handleClicks(gtx, refresh)

	snap := a.Snapshot()

	return layout.Stack{}.Layout(gtx,
		layout.Expanded(func(gtx C) D {
			fillBox(gtx, colShell, 0)
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.layoutTitlebar(gtx) }),
				layout.Rigid(func(gtx C) D { return a.layoutNavStrip(gtx, snap) }),
				layout.Rigid(func(gtx C) D { return a.layoutPendingBanner(gtx, snap) }),
				layout.Flexed(1, func(gtx C) D {
					return a.layoutBody(gtx, snap)
				}),
				layout.Rigid(func(gtx C) D { return a.layoutFooter(gtx) }),
			)
		}),
		layout.Stacked(func(gtx C) D {
			if a.modalKind != modalNone {
				return a.layoutModal(gtx, snap)
			}
			return D{}
		}),
		layout.Stacked(func(gtx C) D {
			return a.layoutToast(gtx)
		}),
	)
}

func (a *App) handleClicks(gtx C, refresh func()) {
	if a.btn("nav:overview").Clicked(gtx) {
		a.view = viewOverview
	}
	if a.btn("nav:matrix").Clicked(gtx) {
		a.view = viewMatrix
	}
	if a.btn("nav:tunnel").Clicked(gtx) {
		a.view = viewTunnel
	}
	if a.btn("nav:logs").Clicked(gtx) {
		a.view = viewLogs
	}
	if a.btn("hdr:hide").Clicked(gtx) && a.onHide != nil {
		a.onHide()
	}
	if a.btn("hdr:mute").Clicked(gtx) {
		muted := a.be.ToggleSoundMuted()
		if muted {
			a.Toast("Sound muted", colWarn)
		} else {
			a.Toast("Sound ON", colOK)
		}
		refresh()
	}
	if a.btn("hdr:calibrate").Clicked(gtx) || a.btn("ov:calibrate").Clicked(gtx) {
		a.runAsync(func() (string, color.NRGBA) {
			s := a.be.Snapshot(true)
			a.SetSnapshot(s)
			return fmt.Sprintf("Calibrated: +%d -%d · %d down", len(s.Calibration.LastAdded), len(s.Calibration.LastRemoved), s.Calibration.BrokenCount), colOK
		}, refresh)
	}
	if a.btn("hdr:settings").Clicked(gtx) {
		a.modalKind = modalHub
	}
	if a.btn("hdr:kill").Clicked(gtx) {
		locked := a.Snapshot().Locked
		a.runAsync(func() (string, color.NRGBA) {
			if locked {
				if err := a.be.UnlockAll("local-user"); err != nil {
					return err.Error(), colDanger
				}
				return "Unlocked all", colOK
			}
			if err := a.be.KillAll("local-user"); err != nil {
				return err.Error(), colDanger
			}
			return "All locked", colDanger
		}, refresh)
	}
	if a.btn("banner:review").Clicked(gtx) {
		a.view = viewOverview
	}
	if a.btn("filter:all").Clicked(gtx) {
		a.extFilter = "all"
	}
	if a.btn("filter:attention").Clicked(gtx) {
		a.extFilter = "attention"
	}
	if a.btn("filter:healthy").Clicked(gtx) {
		a.extFilter = "healthy"
	}
	if a.btn("tunnel:hero").Clicked(gtx) {
		a.view = viewTunnel
	}
	if a.btn("logs:tab:logs").Clicked(gtx) {
		a.logsTab = "logs"
	}
	if a.btn("logs:tab:audit").Clicked(gtx) {
		a.logsTab = "audit"
	}
	if a.btn("logs:mcp:fc").Clicked(gtx) {
		a.logMCP = "figcraft-gatekeeper"
	}
	if a.btn("logs:mcp:harn").Clicked(gtx) {
		a.logMCP = "harn"
	}
	for _, lvl := range []string{"ALL", "INFO", "WARN", "ERR"} {
		if a.btn("logs:lvl:" + lvl).Clicked(gtx) {
			a.logLevel = lvl
		}
	}
	if a.btn("logs:clear").Clicked(gtx) {
		a.be.ClearLogs(a.logMCP)
		a.Toast("Logs cleared", colOK)
		refresh()
	}
	if a.btn("logs:refresh").Clicked(gtx) {
		refresh()
	}
	if a.btn("tunnel:start").Clicked(gtx) {
		a.runAsync(func() (string, color.NRGBA) {
			if err := a.be.TunnelAction("start"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared started", colOK
		}, refresh)
	}
	if a.btn("tunnel:stop").Clicked(gtx) {
		a.runAsync(func() (string, color.NRGBA) {
			if err := a.be.TunnelAction("stop"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared stopped (paused)", colWarn
		}, refresh)
	}
	if a.btn("tunnel:reload").Clicked(gtx) {
		a.runAsync(func() (string, color.NRGBA) {
			if err := a.be.TunnelAction("reload"); err != nil {
				return err.Error(), colDanger
			}
			return "cloudflared reloaded", colOK
		}, refresh)
	}
	if a.btn("matrix:discard").Clicked(gtx) {
		a.staged = map[string]*bool{}
	}
	if a.btn("matrix:undo").Clicked(gtx) {
		a.runAsync(func() (string, color.NRGBA) {
			n, err := a.be.UndoMatrix()
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Reverted %d file(s)", n), colWarn
		}, refresh)
	}
	if a.btn("matrix:apply").Clicked(gtx) {
		var changes []discovery.HarnessChange
		for k, v := range a.staged {
			parts := strings.SplitN(k, "::", 2)
			if len(parts) == 2 {
				changes = append(changes, discovery.HarnessChange{McpID: parts[0], Harness: parts[1], Enabled: v})
			}
		}
		a.staged = map[string]*bool{}
		a.runAsync(func() (string, color.NRGBA) {
			n, err := a.be.ApplyMatrix(changes)
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Applied %d change(s)", n), colOK
		}, refresh)
	}
	if a.btn("modal:close").Clicked(gtx) {
		a.modalKind = modalNone
	}
	if a.btn("modal:open_matrix").Clicked(gtx) {
		a.modalKind = modalNone
		a.view = viewMatrix
	}
	if a.btn("modal:open_uninstall").Clicked(gtx) {
		a.delFolderCB.Value = false
		a.modalKind = modalUninstall
	}
	if a.btn("modal:confirm_uninstall").Clicked(gtx) {
		id := a.modalMCPID
		del := a.delFolderCB.Value
		a.modalKind = modalNone
		a.runAsync(func() (string, color.NRGBA) {
			n, _, err := a.be.UninstallMCP(id, del)
			if err != nil {
				return err.Error(), colDanger
			}
			return fmt.Sprintf("Uninstalled %s (%d client)", id, n), colWarn
		}, refresh)
	}
	if a.btn("hub:toggle_focus").Clicked(gtx) {
		a.be.ToggleAutoFocusPin()
		refresh()
	}
	if a.btn("hub:toggle_mute").Clicked(gtx) {
		a.be.ToggleSoundMuted()
		refresh()
	}
	for _, mode := range []string{"per_chat", "oauth_once", "write_guard"} {
		m := mode
		if a.btn("cfg:mode:" + m).Clicked(gtx) {
			a.runAsync(func() (string, color.NRGBA) {
				if err := a.be.SetApprovalMode(m); err != nil {
					return err.Error(), colDanger
				}
				return "Mode -> " + m + " (restarted)", colOK
			}, refresh)
		}
	}

	snap := a.Snapshot()
	for _, o := range snap.PendingOAuth {
		id := o.ID
		if a.btn("oa:allow:" + id).Clicked(gtx) {
			a.runAsync(func() (string, color.NRGBA) {
				if err := a.be.DecideOAuth(id, true); err != nil {
					return err.Error(), colDanger
				}
				return "OAuth approved", colOK
			}, refresh)
		}
		if a.btn("oa:deny:" + id).Clicked(gtx) {
			a.runAsync(func() (string, color.NRGBA) {
				if err := a.be.DecideOAuth(id, false); err != nil {
					return err.Error(), colDanger
				}
				return "OAuth denied", colWarn
			}, refresh)
		}
	}
	for _, c := range snap.PendingCalls {
		id := c.ID
		for _, dec := range []string{"session", "once", "deny"} {
			d := dec
			if a.btn("pc:" + d + ":" + id).Clicked(gtx) {
				a.runAsync(func() (string, color.NRGBA) {
					if err := a.be.DecideCall(id, d); err != nil {
						return err.Error(), colDanger
					}
					return "Call " + d, colOK
				}, refresh)
			}
		}
	}
	for _, m := range snap.Owned {
		mid := m.ID
		if a.btn("own:cfg:" + mid).Clicked(gtx) {
			a.modalMCPID = mid
			a.modalKind = modalConfig
		}
		if a.btn("own:logs:" + mid).Clicked(gtx) {
			a.logMCP = mid
			a.logsTab = "logs"
			a.view = viewLogs
		}
		if a.btn("own:copy:" + mid).Clicked(gtx) {
			winutil.CopyToClipboard(m.Endpoint)
			a.Toast("Copied endpoint", colOK)
		}
		for _, act := range []string{"start", "stop", "lock", "unlock"} {
			ac := act
			if a.btn("own:" + ac + ":" + mid).Clicked(gtx) {
				a.runAsync(func() (string, color.NRGBA) {
					if err := a.be.MCPAction(mid, ac); err != nil {
						return err.Error(), colDanger
					}
					return mid + ": " + ac, colOK
				}, refresh)
			}
		}
		for _, s := range m.Sessions {
			sid := s.SessionID
			if a.btn("sess:lock:" + sid).Clicked(gtx) {
				a.runAsync(func() (string, color.NRGBA) {
					if err := a.be.LockSession(sid); err != nil {
						return err.Error(), colDanger
					}
					return "Session locked", colWarn
				}, refresh)
			}
			if a.btn("sess:revoke:" + sid).Clicked(gtx) {
				a.runAsync(func() (string, color.NRGBA) {
					if err := a.be.RevokeSession(sid); err != nil {
						return err.Error(), colDanger
					}
					return "Session revoked", colDanger
				}, refresh)
			}
		}
	}
	for _, e := range snap.External {
		eid := e.ID
		if a.btn("ext:info:" + eid).Clicked(gtx) {
			a.modalMCPID = eid
			a.modalKind = modalInspect
		}
		if a.btn("ext:sync:" + eid).Clicked(gtx) {
			a.view = viewMatrix
		}
		if a.btn("mtx:sync:" + eid).Clicked(gtx) {
			for _, h := range discovery.HarnessDefs {
				if v := e.Harnesses[h.ID]; v != nil && !*v {
					t := true
					a.staged[eid+"::"+h.ID] = &t
				}
			}
		}
		for _, h := range discovery.HarnessDefs {
			k := eid + "::" + h.ID
			if a.btn("mtx:cell:" + k).Clicked(gtx) {
				cur := a.cellValue(eid, h.ID, e.Harnesses[h.ID])
				switch {
				case cur == nil:
					t := true
					a.staged[k] = &t
				case *cur:
					f := false
					a.staged[k] = &f
				default:
					a.staged[k] = nil
				}
			}
		}
	}
	for _, u := range snap.Calibration.UnregisteredFolders {
		if a.btn("unreg:copy:" + u.Path).Clicked(gtx) {
			winutil.CopyToClipboard(u.Path)
			a.Toast("Copied folder path", colOK)
		}
	}
}

func (a *App) cellValue(mcpID, hID string, base *bool) *bool {
	if v, ok := a.staged[mcpID+"::"+hID]; ok {
		return v
	}
	return base
}

func (a *App) layoutTitlebar(gtx C) D {
	// Native drag only on primary button press (non-blocking)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &a.dragTag, Kinds: pointer.Press})
		if !ok {
			break
		}
		if pe, ok := ev.(pointer.Event); ok && pe.Kind == pointer.Press && pe.Buttons.Contain(pointer.ButtonPrimary) && a.onDrag != nil {
			a.onDrag()
		}
	}

	return stackBgBorderBottom(gtx, colHeader, colBorder, func(gtx C) D {
		defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, &a.dragTag)
		return layout.Inset{Top: unit.Dp(9), Bottom: unit.Dp(9), Left: unit.Dp(12), Right: unit.Dp(10)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.layoutLogoBadge(gtx) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
						layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "MCPSense", 13.5, colTextPri) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
						layout.Rigid(func(gtx C) D { return a.pillDot(gtx, "Native Go", colOK, colOKBg, colOKBdr) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					snap := a.Snapshot()
					muteTxt := "SFX"
					muteCol := colTextSec
					if snap.SoundMuted {
						muteTxt = "Mute"
						muteCol = colTextMuted
					}
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "hdr:mute", muteTxt, muteCol) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "hdr:calibrate", "Scan", colTextSec) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "hdr:settings", "Set", colTextSec) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "hdr:hide", "X", colTextPri) }),
					)
				}),
			)
		})
	})
}

func (a *App) layoutLogoBadge(gtx C) D {
	return widget.Border{Color: colOKBdr, CornerRadius: unit.Dp(7), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
		return layout.Stack{Alignment: layout.Center}.Layout(gtx,
			layout.Expanded(func(gtx C) D {
				fillBox(gtx, rgb(0x0B1513), 7)
				return D{Size: image.Pt(gtx.Dp(26), gtx.Dp(26))}
			}),
			layout.Stacked(func(gtx C) D {
				sz := gtx.Dp(20)
				if a.hasLogo {
					g2 := gtx
					g2.Constraints = layout.Exact(image.Pt(sz, sz))
					return widget.Image{Src: a.logoOp, Fit: widget.Contain}.Layout(g2)
				}
				return a.lblBold(gtx, "M", 12, colOK)
			}),
		)
	})
}

func (a *App) layoutNavStrip(gtx C, snap backend.LiveSnapshot) D {
	pending := snap.PendingTotal()
	drift := snap.DriftCount()
	killLabel := "Kill & Lock"
	killCol, killBg, killBdr := colDanger, colDangerBg, colDangerBdr
	if snap.Locked {
		killLabel = "Unlock All"
		killCol, killBg, killBdr = colOK, colOKBg, colOKBdr
	}
	return stackBgBorderBottom(gtx, rgb(0x0F1515), colBorder, func(gtx C) D {
		return layout.Inset{Top: unit.Dp(7), Bottom: unit.Dp(7), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					return widget.Border{Color: colBorder, CornerRadius: unit.Dp(9), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
						return layout.Stack{}.Layout(gtx,
							layout.Expanded(func(gtx C) D { fillBox(gtx, colInset, 9); return D{} }),
							layout.Stacked(func(gtx C) D {
								return layout.UniformInset(unit.Dp(3)).Layout(gtx, func(gtx C) D {
									ovLbl := "Overview"
									if pending > 0 {
										ovLbl = fmt.Sprintf("Overview (%d)", pending)
									}
									mxLbl := "Matrix"
									if drift > 0 {
										mxLbl = fmt.Sprintf("Matrix (%d)", drift)
									}
									return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
										layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "nav:overview", ovLbl, a.view == viewOverview) }),
										layout.Rigid(layout.Spacer{Width: unit.Dp(2)}.Layout),
										layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "nav:matrix", mxLbl, a.view == viewMatrix) }),
										layout.Rigid(layout.Spacer{Width: unit.Dp(2)}.Layout),
										layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "nav:tunnel", "Tunnel", a.view == viewTunnel) }),
										layout.Rigid(layout.Spacer{Width: unit.Dp(2)}.Layout),
										layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "nav:logs", "Logs", a.view == viewLogs) }),
									)
								})
							}),
						)
					})
				}),
				layout.Rigid(func(gtx C) D {
					return a.solidBtn(gtx, "hdr:kill", killLabel, killCol, killBg, killBdr)
				}),
			)
		})
	})
}

func (a *App) layoutPendingBanner(gtx C, snap backend.LiveSnapshot) D {
	p := snap.PendingTotal()
	if p == 0 || a.view == viewOverview {
		return D{}
	}
	return stackBgBorderBottom(gtx, colWarnBg, colWarnBdr, func(gtx C) D {
		return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(6), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lbl(gtx, fmt.Sprintf("%d request(s) waiting for PIN", p), 11.5, colWarn) }),
				layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "banner:review", "Review", colWarn, colWarnBg, colWarnBdr) }),
			)
		})
	})
}

func (a *App) layoutBody(gtx C, snap backend.LiveSnapshot) D {
	var widgets []layout.Widget
	switch a.view {
	case viewOverview:
		widgets = a.buildOverview(snap)
	case viewMatrix:
		widgets = a.buildMatrix(snap)
	case viewTunnel:
		widgets = a.buildTunnel(snap)
	case viewLogs:
		widgets = a.buildLogs(snap)
	}
	return layout.Inset{Top: unit.Dp(8), Bottom: unit.Dp(8), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
		ls := material.List(a.th, &a.listMain)
		ls.AnchorStrategy = material.Overlay
		ls.ScrollbarStyle.Indicator.Color = color.NRGBA{R: 255, G: 255, B: 255, A: 42}
		ls.ScrollbarStyle.Indicator.HoverColor = color.NRGBA{R: 255, G: 255, B: 255, A: 72}
		ls.ScrollbarStyle.Track.Color = color.NRGBA{}
		return ls.Layout(gtx, len(widgets), func(gtx C, i int) D {
			return layout.Inset{Bottom: unit.Dp(7)}.Layout(gtx, widgets[i])
		})
	})
}

func (a *App) buildOverview(snap backend.LiveSnapshot) []layout.Widget {
	var out []layout.Widget
	out = append(out, func(gtx C) D { return a.layoutHero(gtx, snap) })

	if snap.PendingTotal() > 0 {
		for _, o := range snap.PendingOAuth {
			item := o
			out = append(out, func(gtx C) D { return a.layoutOAuthCard(gtx, item) })
		}
		for _, c := range snap.PendingCalls {
			item := c
			out = append(out, func(gtx C) D { return a.layoutCallCard(gtx, item) })
		}
	}

	// Search input (full width)
	out = append(out, func(gtx C) D {
		g := gtx
		g.Constraints.Min.X = g.Constraints.Max.X
		return widget.Border{Color: colBorder, CornerRadius: unit.Dp(10), Width: unit.Dp(1)}.Layout(g, func(gtx C) D {
			return layout.Stack{}.Layout(gtx,
				layout.Expanded(func(gtx C) D { fillBox(gtx, colInset, 10); return D{} }),
				layout.Stacked(func(gtx C) D {
					gg := gtx
					gg.Constraints.Min.X = gg.Constraints.Max.X
					return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(6), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gg, func(gtx C) D {
						ed := material.Editor(a.th, &a.searchEd, "Filter owned or external MCPs...")
						ed.TextSize = unit.Sp(12)
						ed.Color = colTextPri
						ed.HintColor = colTextMuted
						return ed.Layout(gtx)
					})
				}),
			)
		})
	})

	q := strings.ToLower(strings.TrimSpace(a.searchEd.Text()))

	out = append(out, func(gtx C) D {
		g := gtx
		g.Constraints.Min.X = g.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(g,
			layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "Owned Services", 12, colTextPri) }),
			layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "ov:calibrate", "Calibrate", colTextSec) }),
		)
	})

	for _, m := range snap.Owned {
		if q != "" && !strings.Contains(strings.ToLower(m.Name), q) && !strings.Contains(strings.ToLower(m.ID), q) {
			continue
		}
		item := m
		out = append(out, func(gtx C) D { return a.layoutOwnedCard(gtx, item) })
	}

	if len(snap.Calibration.UnregisteredFolders) > 0 {
		out = append(out, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "Detected Unregistered Folders", 12, colWarn) }),
				layout.Rigid(func(gtx C) D { return a.pill(gtx, fmt.Sprintf("%d found", len(snap.Calibration.UnregisteredFolders)), colWarn, colWarnBg, colWarnBdr) }),
			)
		})
		for _, u := range snap.Calibration.UnregisteredFolders {
			item := u
			out = append(out, func(gtx C) D {
				return a.card(gtx, colCard, colWarnBdr, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
						layout.Flexed(1, func(gtx C) D {
							return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
								layout.Rigid(func(gtx C) D { return a.lblBold(gtx, item.Name+" ("+item.Kind+")", 12, colTextPri) }),
								layout.Rigid(func(gtx C) D { return a.lbl(gtx, item.Path, 10, colTextMuted) }),
							)
						}),
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "unreg:copy:"+item.Path, "Copy", colTextSec) }),
					)
				})
			})
		}
	}

	// External filter header
	var extAll, extFiltered []discovery.ExternalMcp
	alertCount := 0
	for _, e := range snap.External {
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) && !strings.Contains(strings.ToLower(e.ID), q) {
			continue
		}
		extAll = append(extAll, e)
		isAlert := e.Drift || e.Health == "unreachable" || hasTag(e.RiskTags, "high-risk")
		if isAlert {
			alertCount++
		}
		if a.extFilter == "attention" && !isAlert {
			continue
		}
		if a.extFilter == "healthy" && isAlert {
			continue
		}
		extFiltered = append(extFiltered, e)
	}
	okCount := len(extAll) - alertCount
	out = append(out, func(gtx C) D {
		g := gtx
		g.Constraints.Min.X = g.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(g,
			layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "External MCPs", 12, colTextPri) }),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "filter:all", fmt.Sprintf("All (%d)", len(extAll)), a.extFilter == "all") }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "filter:attention", fmt.Sprintf("Alert (%d)", alertCount), a.extFilter == "attention") }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "filter:healthy", fmt.Sprintf("OK (%d)", okCount), a.extFilter == "healthy") }),
				)
			}),
		)
	})

	for _, e := range extFiltered {
		item := e
		out = append(out, func(gtx C) D { return a.layoutExternalRow(gtx, item) })
	}
	if len(extFiltered) == 0 {
		out = append(out, func(gtx C) D {
			return a.card(gtx, colCard, colBorder, func(gtx C) D {
				return a.lbl(gtx, "No external MCPs in this filter.", 11.5, colTextMuted)
			})
		})
	}
	return out
}

func (a *App) layoutHero(gtx C, snap backend.LiveSnapshot) D {
	bg, bdr, dotCol := colHero, colOKBdr, colOK
	badge, title := "All Systems Healthy", "Local Console Ready"
	runningOwned := 0
	for _, m := range snap.Owned {
		if m.Status == "running" && !m.Locked {
			runningOwned++
		}
	}
	desc := fmt.Sprintf("%d/%d owned active · %d client drift", runningOwned, len(snap.Owned), snap.DriftCount())
	if snap.Locked {
		bg, bdr, dotCol = colHeroLock, colDangerBdr, colDanger
		badge, title = "Locked", "Console Locked"
		desc = "Gatekeeper sessions locked. Click Unlock All when ready."
	} else if p := snap.PendingTotal(); p > 0 {
		bg, bdr, dotCol = colHeroWarn, colWarnBdr, colWarn
		badge, title = "Action Required", fmt.Sprintf("%d Approval(s) Waiting", p)
		desc = "Verify the 4-digit PIN below before allowing access."
	}

	tunTxt, tunCol := "Tunnel OFF", colDanger
	if snap.Tunnel.Running {
		tunTxt, tunCol = "Tunnel ON", colOK
	}

	return a.card(gtx, bg, bdr, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.pillDot(gtx, badge, dotCol, rgb(0x13221D), bdr) }),
					layout.Rigid(func(gtx C) D { return a.solidBtnDot(gtx, "tunnel:hero", tunTxt, tunCol, rgb(0x101817), colBorder) }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D {
				driftCol := colOK
				if snap.DriftCount() > 0 {
					driftCol = colWarn
				}
				return layout.Flex{Alignment: layout.End, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.lblBold(gtx, title, 16, colTextPri) }),
							layout.Rigid(layout.Spacer{Height: unit.Dp(2)}.Layout),
							layout.Rigid(func(gtx C) D { return a.lbl(gtx, desc, 11, colTextSec) }),
						)
					}),
					layout.Rigid(func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.statChip(gtx, "Owned", fmt.Sprintf("%d/%d", runningOwned, len(snap.Owned)), colTextPri) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
							layout.Rigid(func(gtx C) D { return a.statChip(gtx, "External", fmt.Sprintf("%d", len(snap.External)), colTextPri) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
							layout.Rigid(func(gtx C) D { return a.statChip(gtx, "Drift", fmt.Sprintf("%d", snap.DriftCount()), driftCol) }),
						)
					}),
				)
			}),
		)
	})
}

func (a *App) layoutOAuthCard(gtx C, o backend.PendingOAuth) D {
	return a.card(gtx, colWarnBg, colWarnBdr, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "OAuth Login Request", 12.5, colTextPri) }),
							layout.Rigid(func(gtx C) D { return a.lbl(gtx, o.ClientID, 11, colTextSec) }),
						)
					}),
					layout.Rigid(func(gtx C) D { return a.pill(gtx, o.Pin, colWarn, colInset, colWarnBdr) }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "oa:allow:"+o.ID, "Approve PIN "+o.Pin, colOK, colOKBg, colOKBdr) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "oa:deny:"+o.ID, "Deny", colTextSec) }),
				)
			}),
		)
	})
}

func (a *App) layoutCallCard(gtx C, c backend.PendingCall) D {
	return a.card(gtx, colWarnBg, colWarnBdr, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.lblBold(gtx, c.ToolName, 12.5, colTextPri) }),
							layout.Rigid(func(gtx C) D { return a.lbl(gtx, c.SessionID, 11, colTextSec) }),
						)
					}),
					layout.Rigid(func(gtx C) D { return a.pill(gtx, c.Pin, colWarn, colInset, colWarnBdr) }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(5)}.Layout),
			layout.Rigid(func(gtx C) D {
				return a.card(gtx, colInset, colBorder, func(gtx C) D {
					return a.lbl(gtx, config.RedactSecrets(c.ArgsPreview), 10.5, colTextSec)
				})
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "pc:session:"+c.ID, "Allow Chat", colOK, colOKBg, colOKBdr) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
					layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "pc:once:"+c.ID, "Once", colTextPri, colCardElev, colBorder) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
					layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "pc:deny:"+c.ID, "Deny", colTextSec) }),
				)
			}),
		)
	})
}

func (a *App) layoutOwnedCard(gtx C, m backend.OwnedMCP) D {
	stCol, stBg, stBdr, stLbl := colOK, colOKBg, colOKBdr, "Running"
	bdr := colBorder
	if m.Status == "locked" || m.Locked {
		stCol, stBg, stBdr, stLbl = colDanger, colDangerBg, colDangerBdr, "Locked"
		bdr = colDangerBdr
	} else if m.Status == "stopped" {
		stCol, stBg, stBdr, stLbl = colTextSec, colCardElev, colBorder, "Stopped"
	}

	return a.card(gtx, colCard, bdr, func(gtx C) D {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.lblBold(gtx, m.Name, 13, colTextPri) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(7)}.Layout),
							layout.Rigid(func(gtx C) D { return a.pillDot(gtx, stLbl, stCol, stBg, stBdr) }),
						)
					}),
					layout.Rigid(func(gtx C) D {
						startStopAct, startStopLbl := "stop", "Stop"
						if m.Status == "stopped" {
							startStopAct, startStopLbl = "start", "Start"
						}
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "own:cfg:"+m.ID, "Config", colTextPri, colCardElev, colBorder) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
							layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "own:logs:"+m.ID, "Logs", colTextSec) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
							layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "own:"+startStopAct+":"+m.ID, startStopLbl, colTextSec) }),
							layout.Rigid(func(gtx C) D {
								if m.ID != "figcraft-gatekeeper" {
									return D{}
								}
								if m.Locked {
									return layout.Inset{Left: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
										return a.solidBtn(gtx, "own:unlock:"+m.ID, "Unlock", colOK, colOKBg, colOKBdr)
									})
								}
								return layout.Inset{Left: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
									return a.ghostBtn(gtx, "own:lock:"+m.ID, "Lock", colDanger)
								})
							}),
						)
					}),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(5)}.Layout),
			layout.Rigid(func(gtx C) D {
				meta := fmt.Sprintf("PID %d  ·  %.1f MB  ·  Up %s", m.PID, m.RAMMB, config.FormatDuration(m.UptimeSecs))
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.lbl(gtx, meta, 11, colTextSec) }),
					layout.Rigid(func(gtx C) D {
						if m.ApprovalMode == "" {
							return D{}
						}
						return layout.Inset{Left: unit.Dp(7)}.Layout(gtx, func(gtx C) D {
							return a.pill(gtx, m.ApprovalMode, colTextSec, colCardElev, colBorder)
						})
					}),
					layout.Rigid(func(gtx C) D {
						if !m.HasCompanion {
							return D{}
						}
						cTxt, cCol, cBg, cBdr := "app OFF", colWarn, colWarnBg, colWarnBdr
						if m.CompanionRunning {
							cTxt, cCol, cBg, cBdr = "app ON", colOK, colOKBg, colOKBdr
						}
						return layout.Inset{Left: unit.Dp(7)}.Layout(gtx, func(gtx C) D {
							return a.pill(gtx, cTxt, cCol, cBg, cBdr)
						})
					}),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(5)}.Layout),
			layout.Rigid(func(gtx C) D {
				return widget.Border{Color: colBorder, CornerRadius: unit.Dp(8), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
					return layout.Stack{}.Layout(gtx,
						layout.Expanded(func(gtx C) D { fillBox(gtx, colInset, 8); return D{} }),
						layout.Stacked(func(gtx C) D {
							return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(8), Right: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
								return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
									layout.Flexed(1, func(gtx C) D { return a.lbl(gtx, m.Endpoint, 11, colAccent) }),
									layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "own:copy:"+m.ID, "Copy", colTextSec) }),
								)
							})
						}),
					)
				})
			}),
			layout.Rigid(func(gtx C) D {
				if len(m.Sessions) == 0 {
					return D{}
				}
				children := make([]layout.FlexChild, 0, len(m.Sessions))
				for _, s := range m.Sessions {
					sess := s
					children = append(children, layout.Rigid(func(gtx C) D {
						return layout.Inset{Top: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
							return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
								layout.Flexed(1, func(gtx C) D {
									return a.lbl(gtx, fmt.Sprintf("%s  ·  %d calls · %s", sess.Label, sess.ToolCalls, config.FormatDuration(sess.TTLRemainingSecs)), 10.5, colTextSec)
								}),
								layout.Rigid(func(gtx C) D {
									return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
										layout.Rigid(func(gtx C) D {
											if sess.Unlocked {
												return a.ghostBtn(gtx, "sess:lock:"+sess.SessionID, "Lock", colWarn)
											}
											return a.pill(gtx, "Locked", colDanger, colDangerBg, colDangerBdr)
										}),
										layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
										layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "sess:revoke:"+sess.SessionID, "Revoke", colDanger) }),
									)
								}),
							)
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
			}),
		)
	})
}

func (a *App) layoutExternalRow(gtx C, e discovery.ExternalMcp) D {
	bg, bdr := colCard, colBorder
	tileBg, tileCol := colCardElev, colTextPri
	if hasTag(e.RiskTags, "high-risk") {
		tileBg, tileCol = colDangerBg, colDanger
	} else if e.Drift {
		bg, bdr = rgb(0x1E1B12), colWarnBdr
		tileBg, tileCol = colWarnBg, colWarn
	}
	abbr := strings.ToUpper(e.Name)
	if len(abbr) > 2 {
		abbr = abbr[:2]
	}
	hDot := colTextMuted
	switch e.Health {
	case "ok":
		hDot = colOK
	case "unreachable":
		hDot = colDanger
	}

	return a.card(gtx, bg, bdr, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
			layout.Flexed(1, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return widget.Border{Color: bdr, CornerRadius: unit.Dp(7), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
							return layout.Stack{Alignment: layout.Center}.Layout(gtx,
								layout.Expanded(func(gtx C) D {
									fillBox(gtx, tileBg, 7)
									return D{Size: image.Pt(gtx.Dp(28), gtx.Dp(28))}
								}),
								layout.Stacked(func(gtx C) D { return a.lblBold(gtx, abbr, 10.5, tileCol) }),
							)
						})
					}),
					layout.Rigid(layout.Spacer{Width: unit.Dp(9)}.Layout),
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
									layout.Rigid(func(gtx C) D { return a.lblBold(gtx, e.Name, 12.5, colTextPri) }),
									layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
									layout.Rigid(func(gtx C) D { return drawDot(gtx, hDot, 6) }),
									layout.Rigid(func(gtx C) D {
										if !hasTag(e.RiskTags, "high-risk") {
											return D{}
										}
										return layout.Inset{Left: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
											return a.pill(gtx, "High Risk", colDanger, colDangerBg, colDangerBdr)
										})
									}),
									layout.Rigid(func(gtx C) D {
										if !e.Drift {
											return D{}
										}
										return layout.Inset{Left: unit.Dp(5)}.Layout(gtx, func(gtx C) D {
											return a.pill(gtx, "Drift", colWarn, colWarnBg, colWarnBdr)
										})
									}),
								)
							}),
							layout.Rigid(layout.Spacer{Height: unit.Dp(2)}.Layout),
							layout.Rigid(func(gtx C) D {
								children := []layout.FlexChild{
									layout.Rigid(func(gtx C) D { return a.lbl(gtx, e.Transport, 10, colTextMuted) }),
								}
								for _, h := range discovery.HarnessDefs {
									val := e.Harnesses[h.ID]
									if val == nil {
										continue
									}
									pc, pb, pbd := colWarn, colWarnBg, colWarnBdr
									if *val {
										pc, pb, pbd = colOK, colOKBg, colOKBdr
									}
									short := h.Short
									children = append(children, layout.Rigid(func(gtx C) D {
										return layout.Inset{Left: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
											return a.pill(gtx, short, pc, pb, pbd)
										})
									}))
								}
								return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
							}),
						)
					}),
				)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						if !e.Drift {
							return D{}
						}
						return layout.Inset{Right: unit.Dp(4)}.Layout(gtx, func(gtx C) D {
							return a.solidBtn(gtx, "ext:sync:"+e.ID, "Sync", colWarn, colWarnBg, colWarnBdr)
						})
					}),
					layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "ext:info:"+e.ID, "Info", colTextSec) }),
				)
			}),
		)
	})
}

func (a *App) buildMatrix(snap backend.LiveSnapshot) []layout.Widget {
	out := []layout.Widget{
		func(gtx C) D {
			g := gtx
			g.Constraints.Min.X = g.Constraints.Max.X
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(g,
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "Client Availability Matrix", 13, colTextPri) }),
						layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Click cells: ON -> OFF -> remove (.bak saved)", 10.5, colTextMuted) }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return a.solidBtn(gtx, "matrix:undo", fmt.Sprintf("Undo (%d)", snap.BackupCount), colTextPri, colCardElev, colBorder)
				}),
			)
		},
		func(gtx C) D {
			return a.card(gtx, colCard, colBorder, func(gtx C) D {
				rows := []layout.FlexChild{
					layout.Rigid(func(gtx C) D { return a.matrixHeaderRow(gtx) }),
				}
				for _, e := range snap.External {
					item := e
					rows = append(rows, layout.Rigid(func(gtx C) D {
						return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx C) D {
							return a.matrixDataRow(gtx, item)
						})
					}))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
			})
		},
	}

	if len(a.staged) > 0 {
		out = append(out, func(gtx C) D {
			return a.card(gtx, colHero, colOKBdr, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.lblBold(gtx, fmt.Sprintf("%d staged change(s)", len(a.staged)), 12, colOK) }),
					layout.Rigid(func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "matrix:discard", "Discard", colTextSec) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
							layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "matrix:apply", "Apply", colOK, colOKBg, colOKBdr) }),
						)
					}),
				)
			})
		})
	}
	return out
}

func (a *App) matrixHeaderRow(gtx C) D {
	cols := []layout.FlexChild{
		layout.Flexed(1, func(gtx C) D { return a.lblBold(gtx, "MCP", 10.5, colTextMuted) }),
	}
	for _, h := range discovery.HarnessDefs {
		lbl := h.Short
		cols = append(cols, layout.Rigid(func(gtx C) D {
			return fixedCenter(gtx, 54, func(gtx C) D { return a.lblBold(gtx, lbl, 10.5, colTextMuted) })
		}))
	}
	cols = append(cols, layout.Rigid(func(gtx C) D {
		return fixedCenter(gtx, 46, func(gtx C) D { return D{} })
	}))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cols...)
}

func (a *App) matrixDataRow(gtx C, e discovery.ExternalMcp) D {
	cols := []layout.FlexChild{
		layout.Flexed(1, func(gtx C) D {
			txt := e.Name
			c := colTextPri
			if e.Drift {
				txt += " •"
				c = colWarn
			}
			return a.lblBold(gtx, txt, 11.5, c)
		}),
	}
	for _, h := range discovery.HarnessDefs {
		hid := h.ID
		val := a.cellValue(e.ID, hid, e.Harnesses[hid])
		_, staged := a.staged[e.ID+"::"+hid]
		lbl, fg, bg, bdr := "—", colTextMuted, colInset, colBorder
		if val != nil && *val {
			lbl, fg, bg, bdr = "ON", colOK, colOKBg, colOKBdr
		} else if val != nil {
			lbl, fg, bg, bdr = "OFF", colTextSec, colCardElev, colBorderStr
		}
		if staged {
			bdr = colOK
		}
		id := "mtx:cell:" + e.ID + "::" + hid
		cols = append(cols, layout.Rigid(func(gtx C) D {
			return fixedCenter(gtx, 54, func(gtx C) D { return a.solidBtn(gtx, id, lbl, fg, bg, bdr) })
		}))
	}
	cols = append(cols, layout.Rigid(func(gtx C) D {
		return fixedCenter(gtx, 46, func(gtx C) D { return a.ghostBtn(gtx, "mtx:sync:"+e.ID, "Sync", colTextSec) })
	}))
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx, cols...)
}

func (a *App) buildTunnel(snap backend.LiveSnapshot) []layout.Widget {
	t := snap.Tunnel
	stLbl, stCol, stBg, stBdr := "Stopped", colDanger, colDangerBg, colDangerBdr
	if t.Running {
		stLbl, stCol, stBg, stBdr = "Connected", colOK, colOKBg, colOKBdr
	}
	out := []layout.Widget{
		func(gtx C) D {
			return a.card(gtx, colCard, colBorder, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Flexed(1, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(func(gtx C) D {
								return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
									layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "cloudflared Daemon", 13.5, colTextPri) }),
									layout.Rigid(layout.Spacer{Width: unit.Dp(7)}.Layout),
									layout.Rigid(func(gtx C) D { return a.pillDot(gtx, stLbl, stCol, stBg, stBdr) }),
								)
							}),
							layout.Rigid(layout.Spacer{Height: unit.Dp(3)}.Layout),
							layout.Rigid(func(gtx C) D { return a.lbl(gtx, fmt.Sprintf("PID %d  ·  Up %s", t.PID, config.FormatDuration(t.UptimeSecs)), 11, colTextSec) }),
							layout.Rigid(func(gtx C) D { return a.lbl(gtx, t.TunnelID, 10, colTextMuted) }),
						)
					}),
					layout.Rigid(func(gtx C) D {
						if t.Running {
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
								layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "tunnel:reload", "Reload", colTextPri, colCardElev, colBorder) }),
								layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
								layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "tunnel:stop", "Stop", colWarn, colWarnBg, colWarnBdr) }),
							)
						}
						return a.solidBtn(gtx, "tunnel:start", "Start", colOK, colOKBg, colOKBdr)
					}),
				)
			})
		},
		func(gtx C) D { return a.lblBold(gtx, "Ingress Rules", 12, colTextPri) },
	}
	for _, r := range t.Rules {
		rule := r
		out = append(out, func(gtx C) D {
			sLbl, sCol, sBg, sBdr := "Path-Locked", colOK, colOKBg, colOKBdr
			if rule.Safety == "blocked_admin" {
				sLbl, sCol, sBg, sBdr = "Blocked Admin", colDanger, colDangerBg, colDangerBdr
			} else if rule.Safety == "warn_wide" {
				sLbl, sCol, sBg, sBdr = "Wide Path", colWarn, colWarnBg, colWarnBdr
			}
			return a.card(gtx, colCard, colBorder, func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return a.lblBold(gtx, rule.Hostname, 12.5, colTextPri) }),
							layout.Rigid(func(gtx C) D { return a.pill(gtx, sLbl, sCol, sBg, sBdr) }),
						)
					}),
					layout.Rigid(layout.Spacer{Height: unit.Dp(4)}.Layout),
					layout.Rigid(func(gtx C) D { return a.lbl(gtx, "→ "+rule.Service, 11, colAccent) }),
					layout.Rigid(layout.Spacer{Height: unit.Dp(4)}.Layout),
					layout.Rigid(func(gtx C) D {
						return a.card(gtx, colInset, colBorder, func(gtx C) D { return a.lbl(gtx, rule.PathRegex, 10, colTextSec) })
					}),
				)
			})
		})
	}
	out = append(out, func(gtx C) D {
		return a.card(gtx, colOKBg, colOKBdr, func(gtx C) D {
			return a.lbl(gtx, "Security verified: Zero localhost admin ports exposed. MCPSense runs without any HTTP listener.", 11, colOK)
		})
	})
	return out
}

func (a *App) buildLogs(snap backend.LiveSnapshot) []layout.Widget {
	out := []layout.Widget{
		func(gtx C) D {
			g := gtx
			g.Constraints.Min.X = g.Constraints.Max.X
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(g,
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:tab:logs", "Service Logs", a.logsTab == "logs") }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
						layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:tab:audit", "Audit Trail", a.logsTab == "audit") }),
					)
				}),
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "logs:clear", "Clear", colTextSec) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "logs:refresh", "Refresh", colTextSec) }),
					)
				}),
			)
		},
	}

	if a.logsTab == "audit" {
		if len(snap.Audit) == 0 {
			out = append(out, func(gtx C) D { return a.card(gtx, colCard, colBorder, func(gtx C) D { return a.lbl(gtx, "No audit events yet.", 11.5, colTextMuted) }) })
			return out
		}
		for _, ev := range snap.Audit {
			item := ev
			out = append(out, func(gtx C) D {
				return a.card(gtx, colCard, colBorder, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
						layout.Rigid(func(gtx C) D {
							return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
								layout.Rigid(func(gtx C) D { return a.pill(gtx, item.Event, colTextSec, colCardElev, colBorder) }),
								layout.Rigid(func(gtx C) D { return a.lbl(gtx, item.TS, 10, colTextMuted) }),
							)
						}),
						layout.Rigid(layout.Spacer{Height: unit.Dp(3)}.Layout),
						layout.Rigid(func(gtx C) D { return a.lblBold(gtx, item.MCP+" · "+item.Actor, 11, colTextPri) }),
						layout.Rigid(func(gtx C) D { return a.lbl(gtx, item.Detail, 10.5, colTextSec) }),
					)
				})
			})
		}
		return out
	}

	out = append(out, func(gtx C) D {
		return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:mcp:fc", "FigCraft", a.logMCP == "figcraft-gatekeeper") }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(3)}.Layout),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:mcp:harn", "HARN", a.logMCP == "harn") }),
				)
			}),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:lvl:ALL", "ALL", a.logLevel == "ALL") }),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:lvl:INFO", "INFO", a.logLevel == "INFO") }),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:lvl:WARN", "WARN", a.logLevel == "WARN") }),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "logs:lvl:ERR", "ERR", a.logLevel == "ERR") }),
				)
			}),
		)
	})

	entries := snap.FigcraftLogs
	if a.logMCP == "harn" {
		entries = snap.HarnLogs
	}
	var filtered []layout.Widget
	for _, l := range entries {
		if a.logLevel != "ALL" && l.Level != a.logLevel {
			continue
		}
		line := l
		lcol := colAccent
		if line.Level == "WARN" {
			lcol = colWarn
		} else if line.Level == "ERR" {
			lcol = colDanger
		}
		filtered = append(filtered, func(gtx C) D {
			return layout.Flex{Alignment: layout.Start}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return fixedLeft(gtx, 54, func(gtx C) D { return a.lbl(gtx, line.TS, 10, colTextMuted) }) }),
				layout.Rigid(func(gtx C) D { return fixedLeft(gtx, 36, func(gtx C) D { return a.lblBold(gtx, line.Level, 10, lcol) }) }),
				layout.Flexed(1, func(gtx C) D { return a.lbl(gtx, line.Msg, 10.5, colTextSec) }),
			)
		})
	}
	if len(filtered) == 0 {
		out = append(out, func(gtx C) D { return a.card(gtx, colInset, colBorder, func(gtx C) D { return a.lbl(gtx, "No log lines.", 11, colTextMuted) }) })
	} else {
		out = append(out, func(gtx C) D {
			return a.card(gtx, colInset, colBorder, func(gtx C) D {
				children := make([]layout.FlexChild, 0, len(filtered))
				for _, w := range filtered {
					item := w
					children = append(children, layout.Rigid(func(gtx C) D { return layout.Inset{Bottom: unit.Dp(3)}.Layout(gtx, item) }))
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
			})
		})
	}
	return out
}

func (a *App) layoutModal(gtx C, snap backend.LiveSnapshot) D {
	return layout.Stack{Alignment: layout.Center}.Layout(gtx,
		layout.Expanded(func(gtx C) D { fillBox(gtx, colOverlayBg, 0); return D{} }),
		layout.Stacked(func(gtx C) D {
			return layout.Inset{Left: unit.Dp(22), Right: unit.Dp(22)}.Layout(gtx, func(gtx C) D {
				return a.card(gtx, rgb(0x101616), colBorderStr, func(gtx C) D {
					switch a.modalKind {
					case modalInspect:
						return a.layoutInspectModal(gtx, snap)
					case modalUninstall:
						return a.layoutUninstallModal(gtx, snap)
					case modalConfig:
						return a.layoutConfigModal(gtx, snap)
					case modalHub:
						return a.layoutHubModal(gtx, snap)
					default:
						return D{}
					}
				})
			})
		}),
	)
}

func (a *App) findExt(snap backend.LiveSnapshot, id string) *discovery.ExternalMcp {
	for i := range snap.External {
		if snap.External[i].ID == id {
			return &snap.External[i]
		}
	}
	return nil
}

func (a *App) layoutInspectModal(gtx C, snap backend.LiveSnapshot) D {
	ext := a.findExt(snap, a.modalMCPID)
	if ext == nil {
		return a.ghostBtn(gtx, "modal:close", "Close", colTextSec)
	}
	secTxt := "None detected"
	if ext.HasSecretEnv {
		secTxt = "•••••• (masked)"
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lblBold(gtx, ext.Name, 14, colTextPri) }),
				layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Esc", colTextSec) }),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Transport: "+ext.Transport+"   ·   Health: "+ext.Health, 11.5, colTextSec) }),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D {
			return a.card(gtx, colInset, colBorder, func(gtx C) D { return a.lbl(gtx, ext.Target, 10.5, colAccent) })
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Secrets: "+secTxt, 11, colTextMuted) }),
		layout.Rigid(layout.Spacer{Height: unit.Dp(12)}.Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "modal:open_uninstall", "Uninstall MCP", colDanger, colDangerBg, colDangerBdr) }),
				layout.Rigid(func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Close", colTextSec) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
						layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "modal:open_matrix", "Open Matrix", colOK, colOKBg, colOKBdr) }),
					)
				}),
			)
		}),
	)
}

func (a *App) layoutUninstallModal(gtx C, snap backend.LiveSnapshot) D {
	ext := a.findExt(snap, a.modalMCPID)
	if ext == nil {
		return D{}
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "Uninstall "+ext.Name+"?", 14, colDanger) }),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D {
			return a.card(gtx, colWarnBg, colWarnBdr, func(gtx C) D {
				return a.lbl(gtx, "Removes "+ext.ID+" from all AI client JSON configs (.bak & Undo saved first).", 11, colWarn)
			})
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D {
			if ext.RemovableDir == "" {
				return a.lbl(gtx, "Target is outside watch folders — config entries only.", 10.5, colTextMuted)
			}
			cb := material.CheckBox(a.th, &a.delFolderCB, "Also delete "+ext.RemovableDir)
			cb.Color = colDanger
			cb.TextSize = unit.Sp(11)
			return cb.Layout(gtx)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(12)}.Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceStart}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Cancel", colTextSec) }),
				layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
				layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "modal:confirm_uninstall", "Uninstall", colDanger, colDangerBg, colDangerBdr) }),
			)
		}),
	)
}

func (a *App) layoutConfigModal(gtx C, snap backend.LiveSnapshot) D {
	var target *backend.OwnedMCP
	for i := range snap.Owned {
		if snap.Owned[i].ID == a.modalMCPID {
			target = &snap.Owned[i]
		}
	}
	if target == nil {
		return D{}
	}
	if target.ID == "figcraft-gatekeeper" {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.lblBold(gtx, target.Name+" Config", 14, colTextPri) }),
					layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Esc", colTextSec) }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D { return a.lbl(gtx, "APPROVAL_MODE (saves gatekeeper.env + restarts):", 11, colTextSec) }),
			layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
			layout.Rigid(func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "cfg:mode:per_chat", "per_chat", target.ApprovalMode == "per_chat") }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "cfg:mode:oauth_once", "oauth_once", target.ApprovalMode == "oauth_once") }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(4)}.Layout),
					layout.Rigid(func(gtx C) D { return a.tabBtn(gtx, "cfg:mode:write_guard", "write_guard", target.ApprovalMode == "write_guard") }),
				)
			}),
			layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
			layout.Rigid(func(gtx C) D {
				return a.card(gtx, colInset, colBorder, func(gtx C) D {
					return a.lbl(gtx, fmt.Sprintf("PUBLIC_URL=%s\nGATEKEEPER_PORT=%s  ADMIN_PORT=%s\nFIGCRAFT_ROOT=%s\nIDLE_LOCK_MINUTES=%s  SESSION_TTL_MINUTES=%s",
						target.Env["PUBLIC_URL"], target.Env["GATEKEEPER_PORT"], target.Env["ADMIN_PORT"],
						target.Env["FIGCRAFT_ROOT"], target.Env["IDLE_LOCK_MINUTES"], target.Env["SESSION_TTL_MINUTES"]), 10.5, colTextSec)
				})
			}),
		)
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lblBold(gtx, target.Name, 14, colTextPri) }),
				layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Esc", colTextSec) }),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Data Dir: "+target.DataDir, 11, colTextSec) }),
		layout.Rigid(func(gtx C) D { return a.lbl(gtx, "DB: "+target.DBPath, 11, colTextSec) }),
		layout.Rigid(func(gtx C) D { return a.lbl(gtx, fmt.Sprintf("eager flag (agy-cli): %v", target.EagerMode), 11, colTextSec) }),
	)
}

func (a *App) layoutHubModal(gtx C, snap backend.LiveSnapshot) D {
	autoTxt, autoCol := "Autostart: Not registered", colWarn
	if snap.Autostart {
		autoTxt, autoCol = "Autostart: Active (Task Scheduler)", colOK
	}
	focusTxt := "OFF"
	if snap.AutoFocusPin {
		focusTxt = "ON"
	}
	muteTxt := "OFF"
	if snap.SoundMuted {
		muteTxt = "ON"
	}
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lblBold(gtx, "MCPSense Settings", 14, colTextPri) }),
				layout.Rigid(func(gtx C) D { return a.ghostBtn(gtx, "modal:close", "Esc", colTextSec) }),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Auto-focus popup on PIN", 11.5, colTextPri) }),
				layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "hub:toggle_focus", focusTxt, colOK, colOKBg, colOKBdr) }),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Mute PIN chime", 11.5, colTextPri) }),
				layout.Rigid(func(gtx C) D { return a.solidBtn(gtx, "hub:toggle_mute", muteTxt, colTextPri, colCardElev, colBorder) }),
			)
		}),
		layout.Rigid(layout.Spacer{Height: unit.Dp(8)}.Layout),
		layout.Rigid(func(gtx C) D { return a.pill(gtx, autoTxt, autoCol, colCardElev, colBorder) }),
		layout.Rigid(layout.Spacer{Height: unit.Dp(6)}.Layout),
		layout.Rigid(func(gtx C) D {
			return a.lbl(gtx, "Watch folders: "+strings.Join(a.be.Config().WatchFolders, ", "), 10.5, colTextMuted)
		}),
	)
}

func (a *App) layoutFooter(gtx C) D {
	return stackBgBorderTop(gtx, rgb(0x0A0E0E), colBorder, func(gtx C) D {
		return layout.Inset{Top: unit.Dp(5), Bottom: unit.Dp(5), Left: unit.Dp(12), Right: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Go + Gio UI · closing keeps tray alive", 10, colTextMuted) }),
				layout.Rigid(func(gtx C) D { return a.lbl(gtx, "Esc close UI", 10, colTextMuted) }),
			)
		})
	})
}

func (a *App) layoutToast(gtx C) D {
	a.mu.Lock()
	msg, col, until := a.toastMsg, a.toastTone, a.toastUntil
	a.mu.Unlock()
	if msg == "" || time.Now().After(until) {
		return D{}
	}
	return layout.SE.Layout(gtx, func(gtx C) D {
		return layout.Inset{Bottom: unit.Dp(34), Right: unit.Dp(12)}.Layout(gtx, func(gtx C) D {
			return a.card(gtx, colCardElev, colBorderStr, func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx C) D { return drawDot(gtx, col, 6) }),
					layout.Rigid(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(func(gtx C) D { return a.lbl(gtx, msg, 11, col) }),
				)
			})
		})
	})
}

// ---------- tiny reusable primitives ----------

func (a *App) lbl(gtx C, s string, sp float32, c color.NRGBA) D {
	l := material.Label(a.th, unit.Sp(sp), s)
	l.Color = c
	return l.Layout(gtx)
}

func (a *App) lblBold(gtx C, s string, sp float32, c color.NRGBA) D {
	l := material.Label(a.th, unit.Sp(sp), s)
	l.Color = c
	l.Font.Weight = font.SemiBold
	return l.Layout(gtx)
}

func (a *App) pill(gtx C, s string, fg, bg, bdr color.NRGBA) D {
	return widget.Border{Color: bdr, CornerRadius: unit.Dp(9), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
		return layout.Stack{}.Layout(gtx,
			layout.Expanded(func(gtx C) D { fillBox(gtx, bg, 9); return D{} }),
			layout.Stacked(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(2), Bottom: unit.Dp(2), Left: unit.Dp(7), Right: unit.Dp(7)}.Layout(gtx, func(gtx C) D {
					return a.lblBold(gtx, s, 10, fg)
				})
			}),
		)
	})
}

func (a *App) pillDot(gtx C, s string, fg, bg, bdr color.NRGBA) D {
	return widget.Border{Color: bdr, CornerRadius: unit.Dp(9), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
		return layout.Stack{}.Layout(gtx,
			layout.Expanded(func(gtx C) D { fillBox(gtx, bg, 9); return D{} }),
			layout.Stacked(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(2), Bottom: unit.Dp(2), Left: unit.Dp(7), Right: unit.Dp(7)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return drawDot(gtx, fg, 6) }),
						layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
						layout.Rigid(func(gtx C) D { return a.lblBold(gtx, s, 10, fg) }),
					)
				})
			}),
		)
	})
}

func (a *App) solidBtnDot(gtx C, id, label string, fg, bg, bdr color.NRGBA) D {
	return material.Clickable(gtx, a.btn(id), func(gtx C) D {
		return widget.Border{Color: bdr, CornerRadius: unit.Dp(8), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
			return layout.Stack{}.Layout(gtx,
				layout.Expanded(func(gtx C) D {
					if bg.A > 0 {
						fillBox(gtx, bg, 8)
					}
					return D{}
				}),
				layout.Stacked(func(gtx C) D {
					return layout.Inset{Top: unit.Dp(3.5), Bottom: unit.Dp(3.5), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
							layout.Rigid(func(gtx C) D { return drawDot(gtx, fg, 6) }),
							layout.Rigid(layout.Spacer{Width: unit.Dp(5)}.Layout),
							layout.Rigid(func(gtx C) D {
								l := material.Label(a.th, unit.Sp(11), label)
								l.Color = fg
								l.Font.Weight = font.Medium
								return l.Layout(gtx)
							}),
						)
					})
				}),
			)
		})
	})
}

func drawDot(gtx C, col color.NRGBA, dp float32) D {
	sz := gtx.Dp(unit.Dp(dp))
	if sz < 2 {
		sz = 2
	}
	r := image.Rectangle{Max: image.Pt(sz, sz)}
	paint.FillShape(gtx.Ops, col, clip.Ellipse(r).Op(gtx.Ops))
	return D{Size: r.Max}
}

func (a *App) statChip(gtx C, k, v string, vCol color.NRGBA) D {
	return widget.Border{Color: colBorder, CornerRadius: unit.Dp(9), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
		return layout.Stack{}.Layout(gtx,
			layout.Expanded(func(gtx C) D { fillBox(gtx, rgb(0x0B1311), 9); return D{} }),
			layout.Stacked(func(gtx C) D {
				return layout.Inset{Top: unit.Dp(4), Bottom: unit.Dp(4), Left: unit.Dp(9), Right: unit.Dp(9)}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return a.lbl(gtx, k, 9.5, colTextSec) }),
						layout.Rigid(func(gtx C) D { return a.lblBold(gtx, v, 12.5, vCol) }),
					)
				})
			}),
		)
	})
}

func (a *App) tabBtn(gtx C, id, label string, active bool) D {
	fg, bg, bdr := colTextSec, color.NRGBA{}, color.NRGBA{}
	if active {
		fg, bg, bdr = colTextPri, colCardElev, colBorderStr
	}
	return a.solidBtn(gtx, id, label, fg, bg, bdr)
}

func (a *App) ghostBtn(gtx C, id, label string, fg color.NRGBA) D {
	return a.solidBtn(gtx, id, label, fg, color.NRGBA{}, color.NRGBA{})
}

func (a *App) solidBtn(gtx C, id, label string, fg, bg, bdr color.NRGBA) D {
	return material.Clickable(gtx, a.btn(id), func(gtx C) D {
		return widget.Border{Color: bdr, CornerRadius: unit.Dp(8), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
			return layout.Stack{}.Layout(gtx,
				layout.Expanded(func(gtx C) D {
					if bg.A > 0 {
						fillBox(gtx, bg, 8)
					}
					return D{}
				}),
				layout.Stacked(func(gtx C) D {
					return layout.Inset{Top: unit.Dp(3.5), Bottom: unit.Dp(3.5), Left: unit.Dp(8), Right: unit.Dp(8)}.Layout(gtx, func(gtx C) D {
						l := material.Label(a.th, unit.Sp(11), label)
						l.Color = fg
						l.Font.Weight = font.Medium
						l.Alignment = text.Middle
						return l.Layout(gtx)
					})
				}),
			)
		})
	})
}

func (a *App) card(gtx C, bg, bdr color.NRGBA, w layout.Widget) D {
	return widget.Border{Color: bdr, CornerRadius: unit.Dp(10), Width: unit.Dp(1)}.Layout(gtx, func(gtx C) D {
		return layout.Stack{}.Layout(gtx,
			layout.Expanded(func(gtx C) D { fillBox(gtx, bg, 10); return D{} }),
			layout.Stacked(func(gtx C) D {
				gg := gtx
				gg.Constraints.Min.X = gg.Constraints.Max.X
				return layout.UniformInset(unit.Dp(9)).Layout(gg, w)
			}),
		)
	})
}

func fillBox(gtx C, col color.NRGBA, radiusDp float32) {
	sz := gtx.Constraints.Min
	if sz.X == 0 {
		sz.X = gtx.Constraints.Max.X
	}
	if sz.Y == 0 {
		sz.Y = gtx.Constraints.Max.Y
	}
	r := gtx.Dp(unit.Dp(radiusDp))
	maxR := sz.X / 2
	if sz.Y/2 < maxR {
		maxR = sz.Y / 2
	}
	if r > maxR {
		r = maxR
	}
	if r < 0 {
		r = 0
	}
	rr := clip.UniformRRect(image.Rectangle{Max: sz}, r)
	paint.FillShape(gtx.Ops, col, rr.Op(gtx.Ops))
}

func stackBgBorderBottom(gtx C, bg, bdr color.NRGBA, w layout.Widget) D {
	g := gtx
	g.Constraints.Min.X = g.Constraints.Max.X
	d := layout.Stack{}.Layout(g,
		layout.Expanded(func(gtx C) D { fillBox(gtx, bg, 0); return D{} }),
		layout.Stacked(func(gtx C) D {
			gg := gtx
			gg.Constraints.Min.X = gg.Constraints.Max.X
			return w(gg)
		}),
	)
	paint.FillShape(gtx.Ops, bdr, clip.Rect{Min: image.Pt(0, d.Size.Y-1), Max: d.Size}.Op())
	return d
}

func stackBgBorderTop(gtx C, bg, bdr color.NRGBA, w layout.Widget) D {
	g := gtx
	g.Constraints.Min.X = g.Constraints.Max.X
	d := layout.Stack{}.Layout(g,
		layout.Expanded(func(gtx C) D { fillBox(gtx, bg, 0); return D{} }),
		layout.Stacked(func(gtx C) D {
			gg := gtx
			gg.Constraints.Min.X = gg.Constraints.Max.X
			return w(gg)
		}),
	)
	paint.FillShape(gtx.Ops, bdr, clip.Rect{Max: image.Pt(d.Size.X, 1)}.Op())
	return d
}

func fixedCenter(gtx C, dpW int, w layout.Widget) D {
	px := gtx.Dp(unit.Dp(dpW))
	g2 := gtx
	g2.Constraints.Min.X = px
	g2.Constraints.Max.X = px
	return layout.Center.Layout(g2, w)
}

func fixedLeft(gtx C, dpW int, w layout.Widget) D {
	px := gtx.Dp(unit.Dp(dpW))
	g2 := gtx
	g2.Constraints.Min.X = px
	g2.Constraints.Max.X = px
	return layout.W.Layout(g2, w)
}

func hasTag(tags []string, want string) bool {
	for _, t := range tags {
		if t == want {
			return true
		}
	}
	return false
}
