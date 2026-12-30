//go:build windows

package main

import "testing"

func TestPhysicalWindowSizeForTargetDPI(t *testing.T) {
	for _, tc := range []struct{ dpi, width, height int }{{96, 580, 430}, {120, 725, 538}, {144, 870, 645}} {
		w, h := calcPhysicalWindowSizeForDPI(0, 580, 430, tc.dpi)
		if w != int32(tc.width) || h != int32(tc.height) {
			t.Fatalf("dpi %d: got %d x %d", tc.dpi, w, h)
		}
	}
}

func TestEnumerationCallbackReused(t *testing.T) {
	callback := enumWindowCallback
	for i := 0; i < 128; i++ {
		_ = countVisibleNexoraPopups(0)
	}
	if enumWindowCallback != callback || callback == 0 {
		t.Fatal("enumeration callback changed")
	}
}

func TestComputeCascadedOrigin(t *testing.T) {
	work96 := winRect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	w, h := int32(580), int32(430)

	x0, y0 := computeCascadedOrigin(work96, w, h, 96, 0)
	if x0 != 670 || y0 != 305 {
		t.Fatalf("visible=0 origin = (%d,%d), want (670,305)", x0, y0)
	}

	x1, y1 := computeCascadedOrigin(work96, w, h, 96, 1)
	if x1 != x0+32 || y1 != y0+32 {
		t.Fatalf("visible=1 96dpi origin = (%d,%d), want (%d,%d)", x1, y1, x0+32, y0+32)
	}

	x2, y2 := computeCascadedOrigin(work96, w, h, 96, 2)
	if x2 != x0+64 || y2 != y0+64 {
		t.Fatalf("visible=2 96dpi origin = (%d,%d), want (%d,%d)", x2, y2, x0+64, y0+64)
	}

	// Modulo 5 wrap check: visiblePopups=5 starts back at base center cleanly.
	x5, y5 := computeCascadedOrigin(work96, w, h, 96, 5)
	if x5 != x0 || y5 != y0 {
		t.Fatalf("visible=5 modulo wrap = (%d,%d), want (%d,%d)", x5, y5, x0, y0)
	}

	// 150% DPI scaling: step = 48px, and verify strict clamping inside tight work area.
	tightWork := winRect{Left: 100, Top: 50, Right: 1100, Bottom: 750}
	physW150, physH150 := int32(870), int32(645)
	cx, cy := computeCascadedOrigin(tightWork, physW150, physH150, 144, 3)
	if cx < tightWork.Left || cy < tightWork.Top || cx+physW150 > tightWork.Right || cy+physH150 > tightWork.Bottom {
		t.Fatalf("clamping failed at 144 DPI: (%d,%d) with size (%d,%d) outside %+v", cx, cy, physW150, physH150, tightWork)
	}
}

func TestPresentationPolicy(t *testing.T) {
	for mode, want := range map[string]presentationPolicy{"main": dashboard, "dashboard": dashboard, "capture": interactivePopup, "transfer": interactivePopup, "complete": notification} {
		p := resolveWindowSpec(mode, "p", "j").policy
		if p != want || p.interactive() != (mode != "complete") {
			t.Fatalf("%s policy %d", mode, p)
		}
		start := p.style(wsExToolWindow|wsExTopMost, true)
		end := p.style(start, false)
		if start&wsExNoActivate == 0 || end&wsExTopMost == 0 || p.style(end, false) != end {
			t.Fatalf("%s unexpected styles %x -> %x", mode, start, end)
		}
		if p.interactive() && end != wsExAppWindow|wsExTopMost {
			t.Errorf("%s final style %x", mode, end)
		}
		if mode == "complete" && end&wsExNoActivate == 0 {
			t.Fatal("notification can activate")
		}
	}
}

func TestTemporaryRaiseRespectsPin(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		p := windowPresentation{temporary: true, pinned: pinned}
		if p.releaseRaise() == pinned || p.releaseRaise() || p.pinned != pinned {
			t.Fatalf("pin lost or repeated demotion: %+v", p)
		}
	}
}

func TestRevealShowCommand(t *testing.T) {
	for _, p := range []presentationPolicy{dashboard, interactivePopup} {
		if p.showCommand(true, true) != swRestore || p.showCommand(false, true) != 0 || p.showCommand(false, false) != swShowNoActivate {
			t.Fatalf("unexpected placement for mode %d", p)
		}
	}
	for _, visible := range []bool{true, false} {
		for _, iconic := range []bool{true, false} {
			if notification.showCommand(iconic, visible) != swShowNoActivate {
				t.Fatal("completion requested activation")
			}
		}
	}
}
