package win32

import "testing"

func TestWizardLayoutZeroOverlapAllDPIs(t *testing.T) {
	dpis := []uint32{96, 120, 144, 192}
	for _, dpi := range dpis {
		w := scaleDP(840, dpi)
		h := scaleDP(680, dpi)
		L := ComputeWizardLayout(w, dpi)

		// Verify all cards fit cleanly inside window width & height
		if L.TunCard.Right > w-L.Pad {
			t.Fatalf("dpi=%d: TunCard right %d exceeds window margin %d", dpi, L.TunCard.Right, w-L.Pad)
		}
		if L.ContentBottom > h-scaleDP(30, dpi) {
			t.Fatalf("dpi=%d: ContentBottom %d exceeds window height %d", dpi, L.ContentBottom, h)
		}

		// Verify 5 mode buttons never overlap each other OR the labels below them
		for i := 0; i < 5; i++ {
			if i > 0 && L.ModeBtns[i-1].Overlaps(L.ModeBtns[i]) {
				t.Fatalf("dpi=%d: ModeBtn %d overlaps %d", dpi, i-1, i)
			}
			if L.ModeBtns[i].Overlaps(L.LabelRow1Left) || L.ModeBtns[i].Overlaps(L.LabelRow1Right) {
				t.Fatalf("dpi=%d: ModeBtn %d overlaps LabelRow1 (btn=%+v lbl=%+v)", dpi, i, L.ModeBtns[i], L.LabelRow1Left)
			}
		}

		// Verify LabelRow1 never overlaps EditRow1
		if L.LabelRow1Left.Overlaps(L.EditRow1Left) || L.LabelRow1Right.Overlaps(L.EditRow1Right) {
			t.Fatalf("dpi=%d: LabelRow1 overlaps EditRow1", dpi)
		}

		// Verify EditRow1 never overlaps Preview / LabelRow2
		if L.EditRow1Full.Overlaps(L.Preview) || L.EditRow1Full.Overlaps(L.LabelRow2) {
			t.Fatalf("dpi=%d: EditRow1 overlaps Row2", dpi)
		}

		// Verify EditRow2 never overlaps Action button row
		actionBox := Box{L.EditRow1Full.Left, L.ActionY, L.EditRow1Full.Right, L.ActionY + L.ActionH}
		if L.EditRow2.Overlaps(actionBox) {
			t.Fatalf("dpi=%d: EditRow2 overlaps Action row", dpi)
		}

		// Verify Action row never overlaps NoteBox
		if actionBox.Overlaps(L.NoteBox) {
			t.Fatalf("dpi=%d: Action row overlaps NoteBox", dpi)
		}
	}
}
