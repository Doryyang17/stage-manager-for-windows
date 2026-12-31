package app

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
	"time"

	"github.com/e1roy/stage_manager_for_windows/internal/winapi"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The veil goes all around the window, within the display, and leaves its
// middle, where the flight shows, alone.
func TestVeilBands(t *testing.T) {
	area := winapi.Rect{Right: 2000, Bottom: 1500}
	r := winapi.Rect{Left: 50, Top: 400, Right: 1000, Bottom: 1100}
	bands := veilBands(area, []winapi.Rect{r}, 1)
	covered := func(x, y int32) (n int) {
		for _, b := range bands {
			if b.Contains(winapi.Point{X: x, Y: y}) {
				n++
			}
		}
		return n
	}
	for _, p := range [][2]int32{{0, 700}, {49, 700}, {50, 400}, {51, 1099}, {999, 401}, {1001, 700}, {500, 399}, {500, 1100}, {1099, 1199}} {
		if n := covered(p[0], p[1]); n != 1 {
			t.Errorf("%v is in %d bands, want 1", p, n)
		}
	}
	for _, p := range [][2]int32{{500, 700}, {60, 700}, {1100, 700}, {500, 1200}} {
		if n := covered(p[0], p[1]); n != 0 {
			t.Errorf("%v is in %d bands, want none", p, n)
		}
	}
	for _, b := range bands {
		if b.Left < area.Left || b.Empty() {
			t.Errorf("band %v is off the display, or empty", b)
		}
	}
}

// It holds until it is lifted, then fades without a jump.
func TestVeilFades(t *testing.T) {
	now := time.Now()
	var none *veil
	v := &veil{span: veilIn}
	if none.opacity(now) != 0 || v.opacity(now.Add(time.Hour)) != 1 {
		t.Error("no veil shows, or one not lifted fades")
	}
	v.fades = now
	last := float32(1)
	for d := time.Duration(0); d <= veilIn; d += 8 * time.Millisecond {
		op := v.opacity(now.Add(d))
		if op > last || last-op > 0.15 {
			t.Errorf("%v in: from %v to %v", d, last, op)
		}
		last = op
	}
	if v.opacity(now.Add(veilIn)) != 0 {
		t.Error("it does not go")
	}
}

func solidRGBA(r winapi.Rect, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, int(r.W()), int(r.H())))
	draw.Draw(img, img.Rect, image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

// TestPunchVeilClearsWindowInterior: a leaving veil clears every pixel inside
// the window's rounded rectangle while keeping outside shadows and outside
// corner triangles; a landing veil keeps only the 1px frame line and clears
// the interior rim inside it.
func TestPunchVeilClearsWindowInterior(t *testing.T) {
	was := roundWindows
	defer func() { roundWindows = was }()
	roundWindows = true

	win := winapi.Rect{Left: 200, Top: 34, Right: 1768, Bottom: 968}
	// Top band covers shadow above, corner squares, and 10px of window interior.
	topBand := winapi.Rect{Left: 100, Top: 0, Right: 1868, Bottom: 44}
	// Right band covers 10px of window interior plus 100px of shadow to the right.
	rightBand := winapi.Rect{Left: 1758, Top: 44, Right: 1868, Bottom: 958}
	white := color.RGBA{250, 250, 250, 255}

	// Leaving veil (border=0): window interior AND 1px edge are cleared; shadow
	// outside the window and outside-corner pixel (200,34) stay opaque.
	leaveHole := windowVeilHole(win, 0, 0, 1)
	topLeave := solidRGBA(topBand, white)
	if !punchVeil(topLeave, topBand, []veilHole{leaveHole}, winapi.Rect{}, false, 1) {
		t.Fatal("leaving top band became empty")
	}
	for _, p := range [][2]int32{{200, 34}, {1767, 34}, {500, 33}, {150, 35}} {
		if a := topLeave.RGBAAt(int(p[0]-topBand.Left), int(p[1]-topBand.Top)).A; a != 255 {
			t.Errorf("leaving top band at %v: alpha=%d, want 255", p, a)
		}
	}
	for _, p := range [][2]int32{{500, 34}, {500, 43}, {208, 34}, {205, 40}} {
		if a := topLeave.RGBAAt(int(p[0]-topBand.Left), int(p[1]-topBand.Top)).A; a != 0 {
			t.Errorf("leaving top band interior at %v: alpha=%d, want 0", p, a)
		}
	}
	rightLeave := solidRGBA(rightBand, white)
	punchVeil(rightLeave, rightBand, []veilHole{leaveHole}, winapi.Rect{}, false, 1)
	for x := int32(1758); x < 1768; x++ {
		if a := rightLeave.RGBAAt(int(x-rightBand.Left), 100).A; a != 0 {
			t.Errorf("leaving right band at x=%d: alpha=%d, want 0", x, a)
		}
	}
	if a := rightLeave.RGBAAt(int(1768-rightBand.Left), 100).A; a != 255 {
		t.Errorf("leaving right band shadow at x=1768: alpha=%d, want 255", a)
	}

	// Landing veil (border=1): 1px frameLine at x=1767 stays opaque, while the
	// interior pixels 1758..1766 are cleared.
	landHole := windowVeilHole(win, 0, 1, 1)
	rightLand := solidRGBA(rightBand, white)
	punchVeil(rightLand, rightBand, []veilHole{landHole}, winapi.Rect{}, false, 1)
	for x := int32(1758); x < 1767; x++ {
		if a := rightLand.RGBAAt(int(x-rightBand.Left), 100).A; a != 0 {
			t.Errorf("landing right band interior at x=%d: alpha=%d, want 0", x, a)
		}
	}
	for _, x := range []int32{1767, 1768} {
		if a := rightLand.RGBAAt(int(x-rightBand.Left), 100).A; a != 255 {
			t.Errorf("landing right band edge/shadow at x=%d: alpha=%d, want 255", x, a)
		}
	}

	// Square (maximized) window band completely inside r becomes empty.
	maxWin := winapi.Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1010}
	maxTop := winapi.Rect{Left: 0, Top: 0, Right: 1920, Bottom: 10}
	if punchVeil(solidRGBA(maxTop, white), maxTop, []veilHole{windowVeilHole(maxWin, 1, 0, 1)}, winapi.Rect{}, false, 1) {
		t.Error("maximized window top band inside r should become empty")
	}
}

// TestPunchVeilAvoidsStrip: pixels overlapping the live strip card column are
// cleared with a smooth feather along its inner edge so animating cards are
// never sliced in half by a veil above them.
func TestPunchVeilAvoidsStrip(t *testing.T) {
	band := winapi.Rect{Left: 100, Top: 44, Right: 210, Bottom: 958}
	avoid := winapi.Rect{Left: 0, Top: 0, Right: 176, Bottom: 1080}
	img := solidRGBA(band, color.RGBA{200, 200, 200, 255})
	if !punchVeil(img, band, nil, avoid, false, 1) {
		t.Fatal("left band outside strip became empty")
	}
	if a := img.RGBAAt(int(150-band.Left), 100).A; a != 0 {
		t.Errorf("inside strip card column (x=150): alpha=%d, want 0", a)
	}
	if a := img.RGBAAt(int(175-band.Left), 100).A; a != 0 {
		t.Errorf("inside strip card edge (x=175): alpha=%d, want 0", a)
	}
	mid := img.RGBAAt(int(179-band.Left), 100).A
	if mid == 0 || mid == 255 {
		t.Errorf("feather zone (x=179): alpha=%d, want intermediate", mid)
	}
	if a := img.RGBAAt(int(190-band.Left), 100).A; a != 255 {
		t.Errorf("outside feather beside window (x=190): alpha=%d, want 255", a)
	}
}

// TestStripVeilAvoid: reports the strip's card column on left or right edges
// whenever the strip is visible or about to slide in for a departing switch.
func TestStripVeilAvoid(t *testing.T) {
	mon := winapi.Monitor{Monitor: winapi.Rect{Right: 1920, Bottom: 1080}}
	left := &display{mon: mon, strip: &strip{rect: winapi.Rect{Left: 0, Top: 0, Right: 200, Bottom: 1080}, scale: 1}}
	if r, _ := stripVeilAvoid(left, 6, false); !r.Empty() {
		t.Fatalf("hidden strip with willShow=false returned %v", r)
	}
	r, right := stripVeilAvoid(left, 6, true)
	if right || r.Left != 0 || r.Right <= 160 || r.Right >= 200 {
		t.Fatalf("left strip avoid = %v right=%v, want [0..161..199]", r, right)
	}
	rightDisp := &display{mon: mon, strip: &strip{rect: winapi.Rect{Left: 1720, Top: 0, Right: 1920, Bottom: 1080}, scale: 1, visible: true, placed: true}}
	r, right = stripVeilAvoid(rightDisp, 6, false)
	if !right || r.Right != 1920 || r.Left <= 1720 || r.Left >= 1760 {
		t.Fatalf("right strip avoid = %v right=%v, want [1721..1759..1920]", r, right)
	}
}

// TestVeilLayerRendersCutoutTransparent: when a departing flight shrinks away
// over a punched leaving veil, the background shows cleanly where the window
// used to be instead of a 10px white picture frame.
func TestVeilLayerRendersCutoutTransparent(t *testing.T) {
	was := roundWindows
	defer func() { roundWindows = was }()
	roundWindows = true

	area := winapi.Rect{Right: 600, Bottom: 400}
	win := winapi.Rect{Left: 150, Top: 50, Right: 500, Bottom: 350}
	bg := color.RGBA{40, 80, 120, 255}
	white := color.RGBA{255, 255, 255, 255}
	shadow := color.RGBA{20, 40, 60, 255}

	hole := windowVeilHole(win, 0, 0, 1)
	var bands []veilBand
	for _, b := range veilBands(area, []winapi.Rect{win}, 1) {
		img := solidRGBA(b, shadow)
		// Simulate the captured white window pixels inside win.
		inter := rectIntersect(b, win)
		if !inter.Empty() {
			sub := image.Rect(int(inter.Left-b.Left), int(inter.Top-b.Top), int(inter.Right-b.Left), int(inter.Bottom-b.Top))
			draw.Draw(img, sub, image.NewUniform(white), image.Point{}, draw.Src)
		}
		if punchVeil(img, b, []veilHole{hole}, winapi.Rect{}, false, 1) {
			bands = append(bands, veilBand{at: b, bmp: ui.NewBitmap(img)})
		}
	}
	l := &layer{rect: area, scale: 1, veil: &veil{span: veilOut, bands: bands}}
	tt := ui.NewTester(func() {
		ui.Box().Style(pos(0, 0, 600, 400), style.Background(style.RGB(bg.R, bg.G, bg.B)))
		l.view()
	}, 600, 400)
	tt.Frame()
	got := tt.Image()
	// Inside the vacated 10px rim (just inside right and bottom edges of win),
	// the background shows cleanly rather than white.
	for _, p := range []image.Point{{495, 200}, {499, 200}, {150, 200}, {300, 345}} {
		if c := got.RGBAAt(p.X, p.Y); c != bg {
			t.Errorf("vacated window rim at %v rendered %v, want background %v", p, c, bg)
		}
	}
	// Strictly outside win, the veil's shadow renders intact.
	if c := got.RGBAAt(505, 200); c != shadow {
		t.Errorf("shadow outside window at (505,200) rendered %v, want %v", c, shadow)
	}
}
