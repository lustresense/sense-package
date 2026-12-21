package win32

// Box is a platform-independent pixel rectangle used to guarantee zero UI overlap
// between GDI painted elements and Win32 child EDIT controls across all DPI scales.
type Box struct {
	Left, Top, Right, Bottom int32
}

func (b Box) Overlaps(other Box) bool {
	return b.Left < other.Right && b.Right > other.Left && b.Top < other.Bottom && b.Bottom > other.Top
}

func scaleDP(px int32, dpi uint32) int32 {
	if dpi == 0 {
		dpi = 96
	}
	return int32(int64(px) * int64(dpi) / 96)
}

// WizardLayout computes every card, button, label, and EDIT box rectangle from a single
// deterministic top-down flow so labels and controls can NEVER collide at any DPI.
type WizardLayout struct {
	Pad int32

	HeaderCard Box
	TabRowY    int32
	TabH       int32

	CalCard  Box
	CalTitle Box
	CalDesc  Box
	CalBtn   Box

	ProjCard  Box
	ProjLabel Box
	ProjValue Box
	ProjBtn   Box

	TunCard           Box
	TunHeader         Box
	ModeBtns          [5]Box
	DomainPickerLabel Box
	DomainChips       [4]Box

	// Row 1 inside Step 3 (labels & EDIT inputs)
	LabelRow1Left  Box
	LabelRow1Right Box
	EditRow1Left   Box
	EditRow1Right  Box
	EditRow1Full   Box
	DotSep         Box

	// Row 2 inside Step 3 (Token input for manual mode OR preview URL)
	LabelRow2 Box
	EditRow2  Box
	Preview   Box

	// Action buttons & status footer inside Step 3
	ActionY int32
	ActionH int32
	NoteBox Box

	// Total required content height (excluding toast footer)
	ContentBottom int32
}

func ComputeWizardLayout(w int32, dpi uint32) WizardLayout {
	d := func(v int32) int32 { return scaleDP(v, dpi) }
	pad := d(18)
	cardW := w - pad*2
	innerL := pad + d(16)
	innerR := w - pad - d(16)
	innerW := innerR - innerL

	var L WizardLayout
	L.Pad = pad

	y := d(16)
	// Header
	hdrH := d(64)
	L.HeaderCard = Box{pad, y, w - pad, y + hdrH}
	y += hdrH + d(12)

	// Tabs
	L.TabRowY = y
	L.TabH = d(32)
	y += L.TabH + d(12)

	// Step 1: Calibrate
	calH := d(68)
	L.CalCard = Box{pad, y, w - pad, y + calH}
	L.CalTitle = Box{innerL, y + d(10), innerR - d(124), y + d(30)}
	L.CalDesc = Box{innerL, y + d(34), innerR - d(124), y + d(58)}
	L.CalBtn = Box{innerR - d(112), y + d(18), innerR, y + d(50)}
	y += calH + d(12)

	// Step 2: Project Folder
	projH := d(58)
	L.ProjCard = Box{pad, y, w - pad, y + projH}
	L.ProjLabel = Box{innerL, y + d(8), innerR - d(124), y + d(26)}
	L.ProjValue = Box{innerL, y + d(28), innerR - d(124), y + d(50)}
	L.ProjBtn = Box{innerR - d(112), y + d(13), innerR, y + d(45)}
	y += projH + d(12)

	// Step 3: Tunnel Configuration Card
	tunTop := y
	L.TunHeader = Box{innerL, tunTop + d(12), innerR, tunTop + d(32)}

	// 5 Mode Buttons
	btnTop := tunTop + d(40)
	btnH := d(32)
	gap := d(8)
	btnW := (innerW - gap*4) / 5
	bx := innerL
	for i := 0; i < 5; i++ {
		right := bx + btnW
		if i == 4 {
			right = innerR
		}
		L.ModeBtns[i] = Box{bx, btnTop, right, btnTop + btnH}
		bx += btnW + gap
	}

	// Detected Domains Picker Row (10dp below Mode Buttons, zero overlap!)
	pickTop := btnTop + btnH + d(10)
	pickH := d(26)
	pickLblW := d(116)
	L.DomainPickerLabel = Box{innerL, pickTop, innerL + pickLblW, pickTop + pickH}
	chipStart := innerL + pickLblW + d(8)
	chipGap := d(6)
	chipW := (innerR - chipStart - chipGap*3) / 4
	cx := chipStart
	for i := 0; i < 4; i++ {
		right := cx + chipW
		if i == 3 {
			right = innerR
		}
		L.DomainChips[i] = Box{cx, pickTop, right, pickTop + pickH}
		cx += chipW + chipGap
	}

	// Strict vertical spacing below Domain Picker Row (12dp gap!)
	lbl1Top := pickTop + pickH + d(12)
	lblH := d(20)
	edit1Top := lbl1Top + lblH + d(4)
	editH := d(30)

	// Shared / Subdomain split widths
	pathW := d(160)
	domSharedW := innerW - pathW - d(14)
	if domSharedW < d(180) {
		domSharedW = d(180)
	}
	L.LabelRow1Left = Box{innerL, lbl1Top, innerL + domSharedW, lbl1Top + lblH}
	L.LabelRow1Right = Box{innerL + domSharedW + d(14), lbl1Top, innerR, lbl1Top + lblH}
	L.EditRow1Left = Box{innerL, edit1Top, innerL + domSharedW, edit1Top + editH}
	L.EditRow1Right = Box{innerL + domSharedW + d(14), edit1Top, innerR, edit1Top + editH}
	L.EditRow1Full = Box{innerL, edit1Top, innerR, edit1Top + editH}

	// Subdomain dot separator (when prefix is on left 140dp)
	prefW := d(140)
	L.DotSep = Box{innerL + prefW, edit1Top, innerL + prefW + d(24), edit1Top + editH}

	// Row 2: either Preview URL (for shared/subdomain/apex) or Token input (for manual)
	row2Top := edit1Top + editH + d(14)
	L.Preview = Box{innerL, row2Top, innerR, row2Top + d(22)}
	L.LabelRow2 = Box{innerL, row2Top, innerR, row2Top + lblH}
	L.EditRow2 = Box{innerL, row2Top + lblH + d(4), innerR, row2Top + lblH + d(4) + editH}

	// Action Button Row (placed cleanly below Row 2 with 14dp gap)
	L.ActionY = L.EditRow2.Bottom + d(14)
	L.ActionH = d(34)

	// Footer Note inside Step 3
	noteTop := L.ActionY + L.ActionH + d(10)
	L.NoteBox = Box{innerL, noteTop, innerR, noteTop + d(22)}

	tunBottom := L.NoteBox.Bottom + d(14)
	L.TunCard = Box{pad, tunTop, pad + cardW, tunBottom}
	L.ContentBottom = tunBottom
	return L
}
