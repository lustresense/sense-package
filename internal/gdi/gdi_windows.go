//go:build windows

package gdi

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modGdiplus = windows.NewLazySystemDLL("gdiplus.dll")
	modGdi32   = windows.NewLazySystemDLL("gdi32.dll")
	modUser32  = windows.NewLazySystemDLL("user32.dll")
	modShlwapi = windows.NewLazySystemDLL("shlwapi.dll")

	procGdiplusStartup              = modGdiplus.NewProc("GdiplusStartup")
	procGdiplusShutdown             = modGdiplus.NewProc("GdiplusShutdown")
	procGdipCreateFromHDC           = modGdiplus.NewProc("GdipCreateFromHDC")
	procGdipDeleteGraphics          = modGdiplus.NewProc("GdipDeleteGraphics")
	procGdipSetSmoothingMode        = modGdiplus.NewProc("GdipSetSmoothingMode")
	procGdipSetPixelOffsetMode      = modGdiplus.NewProc("GdipSetPixelOffsetMode")
	procGdipSetInterpolationMode    = modGdiplus.NewProc("GdipSetInterpolationMode")
	procGdipSetClipRectI            = modGdiplus.NewProc("GdipSetClipRectI")
	procGdipResetClip               = modGdiplus.NewProc("GdipResetClip")
	procGdipCreateSolidFill         = modGdiplus.NewProc("GdipCreateSolidFill")
	procGdipCreateLineBrushFromRect = modGdiplus.NewProc("GdipCreateLineBrushFromRectI")
	procGdipDeleteBrush             = modGdiplus.NewProc("GdipDeleteBrush")
	procGdipCreatePath              = modGdiplus.NewProc("GdipCreatePath")
	procGdipDeletePath              = modGdiplus.NewProc("GdipDeletePath")
	procGdipAddPathBezierI          = modGdiplus.NewProc("GdipAddPathBezierI")
	procGdipAddPathLineI            = modGdiplus.NewProc("GdipAddPathLineI")
	procGdipClosePathFigure         = modGdiplus.NewProc("GdipClosePathFigure")
	procGdipFillPath                = modGdiplus.NewProc("GdipFillPath")
	procGdipFillRectangleI          = modGdiplus.NewProc("GdipFillRectangleI")
	procGdipFillEllipseI            = modGdiplus.NewProc("GdipFillEllipseI")
	procGdipCreateBitmapFromStream  = modGdiplus.NewProc("GdipCreateBitmapFromStream")
	procGdipDrawImageRectI          = modGdiplus.NewProc("GdipDrawImageRectI")
	procGdipDisposeImage            = modGdiplus.NewProc("GdipDisposeImage")

	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procCreateFontW            = modGdi32.NewProc("CreateFontW")
	procSetTextColor           = modGdi32.NewProc("SetTextColor")
	procSetBkMode              = modGdi32.NewProc("SetBkMode")
	procCreateRectRgn          = modGdi32.NewProc("CreateRectRgn")
	procSelectClipRgn          = modGdi32.NewProc("SelectClipRgn")
	procCreateSolidBrush       = modGdi32.NewProc("CreateSolidBrush")

	procDrawTextW = modUser32.NewProc("DrawTextW")

	procSHCreateMemStream = modShlwapi.NewProc("SHCreateMemStream")
)

const (
	smoothingModeAntiAlias        = 4
	pixelOffsetModeHalf           = 4
	interpolationModeHighQuality  = 7
	combineModeReplace            = 0
	fillModeAlternate             = 0
	linearGradientModeForwardDiag = 2
	linearGradientModeHorizontal  = 0
	linearGradientModeVertical    = 1
	wrapModeTileFlipXY            = 3

	srcCopy     = 0x00CC0020
	transparent = 1

	fwNormal   = 400
	fwMedium   = 500
	fwSemiBold = 600
	fwBold     = 700

	clearTypeQuality = 5
	defaultCharset   = 1

	DTLeft       = 0x00000000
	DTCenter     = 0x00000001
	DTRight      = 0x00000002
	DTVCenter    = 0x00000004
	DTWordBreak  = 0x00000010
	DTSingleLine = 0x00000020
	DTCalcRect    = 0x00000400
	DTNoPrefix    = 0x00000800
	DTEditControl = 0x00002000
	DTEndEllipsis = 0x00008000
)

type Rect struct {
	X, Y, W, H int32
}

type WinRect struct {
	Left, Top, Right, Bottom int32
}

func (r WinRect) Contains(x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

type Color struct {
	R, G, B, A uint8
}

func RGB(h uint32) Color {
	return Color{R: uint8(h >> 16), G: uint8(h >> 8), B: uint8(h), A: 255}
}

func RGBA(r, g, b, a uint8) Color {
	return Color{R: r, G: g, B: b, A: a}
}

func (c Color) ARGB() uint32 {
	return (uint32(c.A) << 24) | (uint32(c.R) << 16) | (uint32(c.G) << 8) | uint32(c.B)
}

func (c Color) ColorRef() uintptr {
	return uintptr(uint32(c.R) | (uint32(c.G) << 8) | (uint32(c.B) << 16))
}

func (c Color) Mix(other Color, t float64) Color {
	if t <= 0 {
		return c
	}
	if t >= 1 {
		return other
	}
	lerp := func(a, b uint8) uint8 {
		return uint8(float64(a) + (float64(b)-float64(a))*t)
	}
	return Color{R: lerp(c.R, other.R), G: lerp(c.G, other.G), B: lerp(c.B, other.B), A: lerp(c.A, other.A)}
}

type startupInput struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread uint32
	SuppressExternalCodecs   uint32
}

var gdipToken uintptr

func Init() error {
	si := startupInput{GdiplusVersion: 1}
	r, _, _ := procGdiplusStartup.Call(
		uintptr(unsafe.Pointer(&gdipToken)),
		uintptr(unsafe.Pointer(&si)),
		0,
	)
	if r != 0 {
		return fmt.Errorf("GdiplusStartup failed: status=%d", r)
	}
	return nil
}

func Shutdown() {
	if gdipToken != 0 {
		_, _, _ = procGdiplusShutdown.Call(gdipToken)
		gdipToken = 0
	}
}

// LoadPNG loads an embedded PNG byte slice into a GDI+ Bitmap handle.
func LoadPNG(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	stream, _, _ := procSHCreateMemStream.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	if stream == 0 {
		return 0
	}
	// Release COM IStream when done (vtable index 2: Release)
	defer func() {
		vtbl := *(*uintptr)(unsafe.Pointer(stream))
		release := *(*uintptr)(unsafe.Pointer(vtbl + 2*unsafe.Sizeof(uintptr(0))))
		_, _, _ = syscall.SyscallN(release, stream)
	}()

	var bmp uintptr
	r, _, _ := procGdipCreateBitmapFromStream.Call(stream, uintptr(unsafe.Pointer(&bmp)))
	if r != 0 {
		return 0
	}
	return bmp
}

func FreeImage(img uintptr) {
	if img != 0 {
		_, _, _ = procGdipDisposeImage.Call(img)
	}
}

func CreateSolidBrushWin32(c Color) uintptr {
	b, _, _ := procCreateSolidBrush.Call(c.ColorRef())
	return b
}

func DeleteObject(h uintptr) {
	if h != 0 {
		_, _, _ = procDeleteObject.Call(h)
	}
}

type FontKey struct {
	Family string
	Px     int32
	Weight int32
}

// Surface is a flicker-free double-buffered memDC backed by GDI+ (shapes) + GDI ClearType (text).
type Surface struct {
	memDC  uintptr
	memBmp uintptr
	oldBmp uintptr
	w, h   int32

	gfx     uintptr
	hasClip bool
	clip    WinRect

	fonts map[FontKey]uintptr
}

func NewSurface() *Surface {
	return &Surface{fonts: map[FontKey]uintptr{}}
}

func (s *Surface) Close() {
	s.flushGfx()
	for _, f := range s.fonts {
		DeleteObject(f)
	}
	s.fonts = nil
	if s.memDC != 0 {
		if s.oldBmp != 0 {
			_, _, _ = procSelectObject.Call(s.memDC, s.oldBmp)
			s.oldBmp = 0
		}
		DeleteObject(s.memBmp)
		s.memBmp = 0
		_, _, _ = procDeleteDC.Call(s.memDC)
		s.memDC = 0
	}
}

func (s *Surface) EnsureSize(hdc uintptr, w, h int32) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if s.memDC != 0 && s.w == w && s.h == h {
		return
	}
	s.flushGfx()
	if s.memDC != 0 {
		if s.oldBmp != 0 {
			_, _, _ = procSelectObject.Call(s.memDC, s.oldBmp)
		}
		DeleteObject(s.memBmp)
	} else {
		s.memDC, _, _ = procCreateCompatibleDC.Call(hdc)
	}
	s.memBmp, _, _ = procCreateCompatibleBitmap.Call(hdc, uintptr(w), uintptr(h))
	s.oldBmp, _, _ = procSelectObject.Call(s.memDC, s.memBmp)
	_, _, _ = procSetBkMode.Call(s.memDC, transparent)
	s.w, s.h = w, h
}

func (s *Surface) Blit(dstHDC uintptr) {
	s.flushGfx()
	_, _, _ = procBitBlt.Call(dstHDC, 0, 0, uintptr(s.w), uintptr(s.h), s.memDC, 0, 0, srcCopy)
}

func (s *Surface) Font(family string, px int32, weight int32) uintptr {
	if px < 8 {
		px = 8
	}
	k := FontKey{Family: family, Px: px, Weight: weight}
	if f, ok := s.fonts[k]; ok {
		return f
	}
	name, _ := syscall.UTF16PtrFromString(family)
	h, _, _ := procCreateFontW.Call(
		uintptr(uint32(int32(-px))), // negative = exact character height in px
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultCharset,
		0, 0,
		clearTypeQuality,
		0,
		uintptr(unsafe.Pointer(name)),
	)
	s.fonts[k] = h
	return h
}

func (s *Surface) ensureGfx() uintptr {
	if s.gfx != 0 {
		return s.gfx
	}
	var g uintptr
	r, _, _ := procGdipCreateFromHDC.Call(s.memDC, uintptr(unsafe.Pointer(&g)))
	if r != 0 || g == 0 {
		return 0
	}
	_, _, _ = procGdipSetSmoothingMode.Call(g, smoothingModeAntiAlias)
	_, _, _ = procGdipSetPixelOffsetMode.Call(g, pixelOffsetModeHalf)
	_, _, _ = procGdipSetInterpolationMode.Call(g, interpolationModeHighQuality)
	if s.hasClip {
		_, _, _ = procGdipSetClipRectI.Call(g, uintptr(s.clip.Left), uintptr(s.clip.Top),
			uintptr(s.clip.Right-s.clip.Left), uintptr(s.clip.Bottom-s.clip.Top), combineModeReplace)
	}
	s.gfx = g
	return g
}

func (s *Surface) flushGfx() {
	if s.gfx != 0 {
		_, _, _ = procGdipDeleteGraphics.Call(s.gfx)
		s.gfx = 0
	}
}

func (s *Surface) SetClip(r WinRect) {
	s.flushGfx()
	s.hasClip = true
	s.clip = r
	rgn, _, _ := procCreateRectRgn.Call(uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	if rgn != 0 {
		_, _, _ = procSelectClipRgn.Call(s.memDC, rgn)
		DeleteObject(rgn)
	}
}

func (s *Surface) ResetClip() {
	s.flushGfx()
	s.hasClip = false
	_, _, _ = procSelectClipRgn.Call(s.memDC, 0)
	if s.gfx != 0 {
		_, _, _ = procGdipResetClip.Call(s.gfx)
	}
}

func (s *Surface) FillRect(x, y, w, h int32, c Color) {
	if w <= 0 || h <= 0 || c.A == 0 {
		return
	}
	g := s.ensureGfx()
	if g == 0 {
		return
	}
	var brush uintptr
	_, _, _ = procGdipCreateSolidFill.Call(uintptr(c.ARGB()), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	_, _, _ = procGdipFillRectangleI.Call(g, brush, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
	_, _, _ = procGdipDeleteBrush.Call(brush)
}

func (s *Surface) FillGradientRect(x, y, w, h int32, c1, c2 Color, radius int32) {
	if w <= 0 || h <= 0 {
		return
	}
	g := s.ensureGfx()
	if g == 0 {
		return
	}
	rc := Rect{X: x, Y: y, W: w, H: h}
	var brush uintptr
	_, _, _ = procGdipCreateLineBrushFromRect.Call(
		uintptr(unsafe.Pointer(&rc)),
		uintptr(c1.ARGB()),
		uintptr(c2.ARGB()),
		linearGradientModeForwardDiag,
		wrapModeTileFlipXY,
		uintptr(unsafe.Pointer(&brush)),
	)
	if brush == 0 {
		return
	}
	if radius > 0 {
		path := makeRoundRectPath(x, y, w, h, radius)
		if path != 0 {
			_, _, _ = procGdipFillPath.Call(g, brush, path)
			_, _, _ = procGdipDeletePath.Call(path)
		}
	} else {
		_, _, _ = procGdipFillRectangleI.Call(g, brush, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
	}
	_, _, _ = procGdipDeleteBrush.Call(brush)
}

// makeRoundRectPath builds a smooth rounded-rectangle path using ONLY integer Bezier coordinates.
func makeRoundRectPath(x, y, w, h, r int32) uintptr {
	maxR := w / 2
	if h/2 < maxR {
		maxR = h / 2
	}
	if r > maxR {
		r = maxR
	}
	if r < 1 {
		r = 1
	}
	// Cubic Bezier control-point ratio for a quarter circle: 4*(sqrt(2)-1)/3 ≈ 0.55228475
	k := int32(math.Round(float64(r) * 0.55228475))

	var path uintptr
	_, _, _ = procGdipCreatePath.Call(fillModeAlternate, uintptr(unsafe.Pointer(&path)))
	if path == 0 {
		return 0
	}

	x0, y0 := x, y
	x1, y1 := x+w, y+h

	// Top edge -> top-right arc
	_, _, _ = procGdipAddPathLineI.Call(path, uintptr(x0+r), uintptr(y0), uintptr(x1-r), uintptr(y0))
	_, _, _ = procGdipAddPathBezierI.Call(path,
		uintptr(x1-r), uintptr(y0),
		uintptr(x1-r+k), uintptr(y0),
		uintptr(x1), uintptr(y0+r-k),
		uintptr(x1), uintptr(y0+r))
	// Right edge -> bottom-right arc
	_, _, _ = procGdipAddPathLineI.Call(path, uintptr(x1), uintptr(y0+r), uintptr(x1), uintptr(y1-r))
	_, _, _ = procGdipAddPathBezierI.Call(path,
		uintptr(x1), uintptr(y1-r),
		uintptr(x1), uintptr(y1-r+k),
		uintptr(x1-r+k), uintptr(y1),
		uintptr(x1-r), uintptr(y1))
	// Bottom edge -> bottom-left arc
	_, _, _ = procGdipAddPathLineI.Call(path, uintptr(x1-r), uintptr(y1), uintptr(x0+r), uintptr(y1))
	_, _, _ = procGdipAddPathBezierI.Call(path,
		uintptr(x0+r), uintptr(y1),
		uintptr(x0+r-k), uintptr(y1),
		uintptr(x0), uintptr(y1-r+k),
		uintptr(x0), uintptr(y1-r))
	// Left edge -> top-left arc
	_, _, _ = procGdipAddPathLineI.Call(path, uintptr(x0), uintptr(y1-r), uintptr(x0), uintptr(y0+r))
	_, _, _ = procGdipAddPathBezierI.Call(path,
		uintptr(x0), uintptr(y0+r),
		uintptr(x0), uintptr(y0+r-k),
		uintptr(x0+r-k), uintptr(y0),
		uintptr(x0+r), uintptr(y0))
	_, _, _ = procGdipClosePathFigure.Call(path)
	return path
}

func (s *Surface) FillRoundRect(x, y, w, h, r int32, c Color) {
	if w <= 0 || h <= 0 || c.A == 0 {
		return
	}
	if r <= 0 {
		s.FillRect(x, y, w, h, c)
		return
	}
	g := s.ensureGfx()
	if g == 0 {
		return
	}
	var brush uintptr
	_, _, _ = procGdipCreateSolidFill.Call(uintptr(c.ARGB()), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	path := makeRoundRectPath(x, y, w, h, r)
	if path != 0 {
		_, _, _ = procGdipFillPath.Call(g, brush, path)
		_, _, _ = procGdipDeletePath.Call(path)
	}
	_, _, _ = procGdipDeleteBrush.Call(brush)
}

// FillBorderedRoundRect draws an anti-aliased rounded rectangle with a crisp 1px border (no float ABI calls).
func (s *Surface) FillBorderedRoundRect(x, y, w, h, r int32, bg, bdr Color) {
	if bdr.A > 0 {
		s.FillRoundRect(x, y, w, h, r, bdr)
		if bg.A > 0 {
			ir := r - 1
			if ir < 0 {
				ir = 0
			}
			s.FillRoundRect(x+1, y+1, w-2, h-2, ir, bg)
		}
		return
	}
	s.FillRoundRect(x, y, w, h, r, bg)
}

func (s *Surface) FillGradientBorderedRoundRect(x, y, w, h, r int32, c1, c2, bdr Color) {
	if bdr.A > 0 {
		s.FillRoundRect(x, y, w, h, r, bdr)
		ir := r - 1
		if ir < 0 {
			ir = 0
		}
		s.FillGradientRect(x+1, y+1, w-2, h-2, c1, c2, ir)
		return
	}
	s.FillGradientRect(x, y, w, h, c1, c2, r)
}

func (s *Surface) FillDot(x, y, d int32, c Color) {
	if d <= 0 || c.A == 0 {
		return
	}
	g := s.ensureGfx()
	if g == 0 {
		return
	}
	var brush uintptr
	_, _, _ = procGdipCreateSolidFill.Call(uintptr(c.ARGB()), uintptr(unsafe.Pointer(&brush)))
	if brush == 0 {
		return
	}
	_, _, _ = procGdipFillEllipseI.Call(g, brush, uintptr(x), uintptr(y), uintptr(d), uintptr(d))
	_, _, _ = procGdipDeleteBrush.Call(brush)
}

func (s *Surface) DrawImage(img uintptr, x, y, w, h int32) {
	if img == 0 || w <= 0 || h <= 0 {
		return
	}
	g := s.ensureGfx()
	if g == 0 {
		return
	}
	_, _, _ = procGdipDrawImageRectI.Call(g, img, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
}

func (s *Surface) MeasureText(text string, family string, px, weight int32, maxW int32, flags uint32) (int32, int32) {
	if text == "" {
		return 0, px + 2
	}
	s.flushGfx()
	f := s.Font(family, px, weight)
	old, _, _ := procSelectObject.Call(s.memDC, f)
	defer procSelectObject.Call(s.memDC, old)

	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return 0, px + 2
	}
	rc := WinRect{Left: 0, Top: 0, Right: maxW, Bottom: 0}
	_, _, _ = procDrawTextW.Call(
		s.memDC,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		uintptr(unsafe.Pointer(&rc)),
		uintptr(flags|DTCalcRect|DTNoPrefix),
	)
	return rc.Right - rc.Left, rc.Bottom - rc.Top
}

func (s *Surface) DrawText(text string, rc WinRect, family string, px, weight int32, c Color, flags uint32) {
	if text == "" || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return
	}
	s.flushGfx()
	f := s.Font(family, px, weight)
	old, _, _ := procSelectObject.Call(s.memDC, f)
	defer procSelectObject.Call(s.memDC, old)
	_, _, _ = procSetTextColor.Call(s.memDC, c.ColorRef())
	_, _, _ = procSetBkMode.Call(s.memDC, transparent)

	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return
	}
	r := rc
	_, _, _ = procDrawTextW.Call(
		s.memDC,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)-1),
		uintptr(unsafe.Pointer(&r)),
		uintptr(flags|DTNoPrefix),
	)
}
