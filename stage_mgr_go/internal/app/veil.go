package app

import (
	"image"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/e1roy/stage_manager_for_windows/internal/catalog"
	"github.com/e1roy/stage_manager_for_windows/internal/winapi"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A flight and the real window it stands in for each cast a shadow, and they
// cannot be swapped in one frame of the desktop: what the layer draws shows
// zero to two frames later than a window moves. Both shadows, or neither,
// flash up for the frames between. Nor are they alike: DWM's is far darker
// around a dark window than around a light one.
//
// So the swap is made out of sight. A veil is a picture of the screen around
// the window, put over that very place: nothing changes as it shows. Under it
// the real window comes or goes, whichever frame that is, and then the veil
// fades, from the one shadow to the other.
const (
	// veilShown is how long a veil drawn takes to be on the screen for sure.
	veilShown = 25 * time.Millisecond
	// veilIn is how long the veil fades over a window that landed, and
	// veilOut around the place one took off from: shorter, as the window is
	// on its way and its old shadow must not stay behind.
	veilIn  = 120 * time.Millisecond
	veilOut = 60 * time.Millisecond
	// veilWait is how long a veil waits for the windows to come home under it.
	veilWait = 300 * time.Millisecond
	// veilReach is how far around a window it goes, in DIPs: past there its
	// shadow is too faint to see come and go.
	veilReach = 100
	// veilMost is the most pixels it may have: past that, taking and showing
	// it would cost the animation frames.
	veilMost = 14_000_000
)

// veil is a picture of parts of the screen, shown under the flights.
type veil struct {
	bands []veilBand
	span  time.Duration
	// fades is when it begins to fade, zero until then.
	fades time.Time
}

type veilBand struct {
	at  winapi.Rect // in screen pixels
	bmp *ui.Bitmap
}

// opacity is how opaque v is at now; a nil one is not there.
func (v *veil) opacity(now time.Time) float32 {
	switch {
	case v == nil:
		return 0
	case v.fades.IsZero():
		return 1
	}
	p := min(max(float32(now.Sub(v.fades))/float32(v.span), 0), 1)
	return 1 - p*p*(3-2*p)
}

// veilBands are the parts of the screen a veil around windows at rects takes:
// for each, above, below, left and right of what lies within its corners,
// within area.
func veilBands(area winapi.Rect, rects []winapi.Rect, scale float64) []winapi.Rect {
	var out []winapi.Rect
	for _, r := range rects {
		o := r.Inset(-int32(veilReach * scale))
		// Under the rounded corners and the line around the window too.
		in := r.Inset(int32((windowRadius + 2) * scale))
		for _, b := range []winapi.Rect{
			{Left: o.Left, Top: o.Top, Right: o.Right, Bottom: in.Top},
			{Left: o.Left, Top: in.Bottom, Right: o.Right, Bottom: o.Bottom},
			{Left: o.Left, Top: in.Top, Right: in.Left, Bottom: in.Bottom},
			{Left: in.Right, Top: in.Top, Right: o.Right, Bottom: in.Bottom},
		} {
			b = winapi.Rect{Left: max(b.Left, area.Left), Top: max(b.Top, area.Top), Right: min(b.Right, area.Right), Bottom: min(b.Bottom, area.Bottom)}
			if !b.Empty() {
				out = append(out, b)
			}
		}
	}
	return out
}

// veilHole is a window cut out of a veil so the veil keeps only the shadow
// and corner exterior around it, never opaque interior pixels of the window
// itself. On landing, border keeps the thin DWM frame line in the veil while
// the real window comes home under it; on leaving, border is zero so nothing
// of the departing window remains behind as it shrinks away.
type veilHole struct {
	rect   winapi.Rect
	radius float64 // corner radius in pixels
	border int32   // frame line pixels to keep around the hole
}

// windowVeilHole builds the veil cutout for a window at r on a display of scale.
func windowVeilHole(r winapi.Rect, square float32, border float64, scale float64) veilHole {
	rad := float64(stillRadius(float32(float64(r.H())/scale))*(1-square)) * scale
	return veilHole{
		rect:   r,
		radius: rad,
		border: max(int32(math.Round(border)), 0),
	}
}

func rectIntersect(a, b winapi.Rect) winapi.Rect {
	return winapi.Rect{
		Left:   max(a.Left, b.Left),
		Top:    max(a.Top, b.Top),
		Right:  min(a.Right, b.Right),
		Bottom: min(a.Bottom, b.Bottom),
	}
}

// stripVeilAvoid returns the screen band occupied by display d's strip cards
// so a veil drawn on the topmost flight layer never freezes or slices live
// sliding cards underneath it, and whether the strip sits on the right edge.
func stripVeilAvoid(d *display, tilt int, willShow bool) (winapi.Rect, bool) {
	if d == nil || d.strip == nil {
		return winapi.Rect{}, false
	}
	s := d.strip
	if (!s.visible && !willShow) || s.rect.Empty() || s.scale <= 0 {
		return winapi.Rect{}, false
	}
	w := float32(float64(s.rect.W()) / s.scale)
	pw := max(w-stripPadLeft-stripPadRight, 40)
	ph := min(pw*0.66, maxCardHeight)
	rest, _ := cardTilts(tilt)
	rx, _ := turnedCard(pw, ph, rest, sight(d.mon.Monitor, s.scale))
	// Keep clear of resting, lifted and sliding cards plus their drop shadow,
	// while leaving the gap beside an adjacent stage window veiled.
	reach := min(int32(math.Ceil(float64(stripPadLeft+rx*cardHoverLift+8)*s.scale)), s.rect.W())
	if s.placed {
		return winapi.Rect{Left: s.rect.Right - reach, Top: s.rect.Top, Right: s.rect.Right, Bottom: s.rect.Bottom}, true
	}
	return winapi.Rect{Left: s.rect.Left, Top: s.rect.Top, Right: s.rect.Left + reach, Bottom: s.rect.Bottom}, false
}

// punchVeil clears pixels inside every window cutout of holes and clears (with
// a short inner feather) pixels overlapping avoid, returning whether any
// non-transparent pixel remains in img.
func punchVeil(img *image.RGBA, band winapi.Rect, holes []veilHole, avoid winapi.Rect, avoidRight bool, scale float64) bool {
	for _, h := range holes {
		hole := h.rect.Inset(h.border)
		if hole.Empty() {
			continue
		}
		inter := rectIntersect(band, hole)
		if inter.Empty() {
			continue
		}
		rad := max(h.radius-float64(h.border), 0)
		cutRad := rad
		if h.border == 0 && rad > 0 {
			// Clear the half-pixel anti-aliased fringe along a departing
			// window's rounded corners so no bright dots linger behind.
			cutRad += 0.5
		}
		cutSq := cutRad * cutRad
		for py := inter.Top; py < inter.Bottom; py++ {
			row := int(py-band.Top) * img.Stride
			cy := float64(py) + 0.5
			var ky float64
			if rad > 0 {
				if top := float64(hole.Top) + rad; cy < top {
					ky = top - cy
				} else if bot := float64(hole.Bottom) - rad; cy > bot {
					ky = cy - bot
				}
			}
			for px := inter.Left; px < inter.Right; px++ {
				if rad > 0 && ky > 0 {
					cx := float64(px) + 0.5
					var kx float64
					if left := float64(hole.Left) + rad; cx < left {
						kx = left - cx
					} else if right := float64(hole.Right) - rad; cx > right {
						kx = cx - right
					}
					if kx > 0 && kx*kx+ky*ky > cutSq {
						continue
					}
				}
				o := row + int(px-band.Left)*4
				img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = 0, 0, 0, 0
			}
		}
	}
	if !avoid.Empty() {
		feather := max(int32(math.Round(8*scale)), 1)
		zone := avoid
		if avoidRight {
			zone.Left -= feather
		} else {
			zone.Right += feather
		}
		inter := rectIntersect(band, zone)
		for py := inter.Top; py < inter.Bottom; py++ {
			row := int(py-band.Top) * img.Stride
			for px := inter.Left; px < inter.Right; px++ {
				o := row + int(px-band.Left)*4
				if (!avoidRight && px < avoid.Right) || (avoidRight && px >= avoid.Left) {
					img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = 0, 0, 0, 0
					continue
				}
				var k float64
				if avoidRight {
					k = float64(avoid.Left-px) / float64(feather+1)
				} else {
					k = float64(px-avoid.Right+1) / float64(feather+1)
				}
				img.Pix[o] = uint8(math.Round(float64(img.Pix[o]) * k))
				img.Pix[o+1] = uint8(math.Round(float64(img.Pix[o+1]) * k))
				img.Pix[o+2] = uint8(math.Round(float64(img.Pix[o+2]) * k))
				img.Pix[o+3] = uint8(math.Round(float64(img.Pix[o+3]) * k))
			}
		}
	}
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 {
			return true
		}
	}
	return false
}

// takeVeil takes a veil around windows described by holes off the screen,
// punches out each window interior and the live strip column avoid, and hands
// the result to fn on the main thread, nil if it cannot be had or is empty.
func takeVeil(area winapi.Rect, holes []veilHole, avoid winapi.Rect, avoidRight bool, scale float64, span time.Duration, fn func(*veil)) {
	rects := make([]winapi.Rect, len(holes))
	for i, h := range holes {
		rects[i] = h.rect
	}
	bands := veilBands(area, rects, scale)
	px := 0
	for _, b := range bands {
		px += int(b.W()) * int(b.H())
	}
	if len(bands) == 0 || px > veilMost {
		fn(nil)
		return
	}
	t0 := time.Now()
	got := make([]veilBand, len(bands))
	failed := make([]bool, len(bands))
	go func() {
		var wg sync.WaitGroup
		for i, b := range bands {
			wg.Go(func() {
				img := winapi.CaptureScreen(b)
				if img == nil {
					failed[i] = true
					return
				}
				if !punchVeil(img, b, holes, avoid, avoidRight, scale) {
					return
				}
				got[i] = veilBand{b, ui.NewBitmap(img)}
			})
		}
		wg.Wait()
		mygo.RunOnMain(timed(func() {
			var kept []veilBand
			for i, b := range got {
				if failed[i] {
					fn(nil)
					return
				}
				if b.bmp != nil {
					kept = append(kept, b)
				}
			}
			if len(kept) == 0 {
				fn(nil)
				return
			}
			debugf("veil: %.1f MP taken in %v", float64(px)/1e6, time.Since(t0).Round(100*time.Microsecond))
			fn(&veil{span: span, bands: kept})
		}))
	}()
}

// early is a veil taken for a switch before its flights are ready to go.
type early struct {
	holes      []veilHole
	avoid      winapi.Rect
	avoidRight bool
	v          *veil
	done       bool
	fn         func(*veil) // who waits for it, once someone does
}

// foresee takes the veil the windows ws are to leave display d under now,
// while their stills are taken, so that the flights need not wait for it.
func (f *flights) foresee(d *display, ws []catalog.Window) {
	delete(f.early, d.mon.Device)
	if len(ws) == 0 {
		return
	}
	scale := d.mon.Scale()
	avoid, avoidRight := stripVeilAvoid(d, f.a.settings.Tilt, true)
	e := &early{avoid: avoid, avoidRight: avoidRight}
	for _, w := range ws {
		e.holes = append(e.holes, windowVeilHole(w.Frame, squareness(w.HWND), 0, scale))
	}
	f.early[d.mon.Device] = e
	takeVeil(d.mon.Monitor, e.holes, avoid, avoidRight, scale, veilOut, func(v *veil) {
		e.v, e.done = v, true
		if e.fn != nil {
			e.fn(v)
		}
	})
}

// leavingVeil hands fn the veil for the windows described by holes to leave
// display d under: the one foreseen, if it was taken for them, else a new one.
func (f *flights) leavingVeil(d *display, holes []veilHole, fn func(*veil)) {
	e := f.early[d.mon.Device]
	delete(f.early, d.mon.Device)
	avoid, avoidRight := stripVeilAvoid(d, f.a.settings.Tilt, true)
	same := e != nil && len(e.holes) == len(holes) && e.avoid == avoid && e.avoidRight == avoidRight
	for _, h := range holes {
		same = same && slices.Contains(e.holes, h)
	}
	switch {
	case !same:
		takeVeil(d.mon.Monitor, holes, avoid, avoidRight, d.mon.Scale(), veilOut, fn)
	case e.done:
		fn(e.v)
	default:
		e.fn = fn
	}
}

// drawVeil shows the layer's veil, under the flights.
func (l *layer) drawVeil(now time.Time) {
	op := l.veil.opacity(now)
	if op <= 0 {
		l.veil = nil
		return
	}
	for _, b := range l.veil.bands {
		ui.Image(b.bmp).Fit(ui.FillBox).Style(pos(
			float32(float64(b.at.Left-l.rect.Left)/l.scale), float32(float64(b.at.Top-l.rect.Top)/l.scale),
			float32(float64(b.at.W())/l.scale), float32(float64(b.at.H())/l.scale)), style.Opacity(op))
	}
	if !l.veil.fades.IsZero() {
		l.v.redraw()
	}
}

// lift lets the layer's veil v fade, if it still shows it.
func (l *layer) lift(v *veil) {
	if v != nil && l.veil == v && v.fades.IsZero() {
		v.fades = time.Now()
		l.v.redraw()
	}
}

// liftOnceHome lets v fade once the real windows the flights of list land as
// show where they land, or after veilWait.
func (l *layer) liftOnceHome(v *veil, list []flight) {
	at := map[winapi.HWND]winapi.Rect{}
	for i := range list {
		if fl := &list[i]; fl.lands {
			at[fl.hwnd] = rectOf(fl.to)
		}
	}
	go func() {
		for end := time.Now().Add(veilWait); len(at) > 0 && time.Now().Before(end); time.Sleep(4 * time.Millisecond) {
			for h, r := range at {
				// What DWM drew last, not only where the window was put.
				if winapi.FrameBounds(h) == r || !winapi.IsWindow(h) {
					delete(at, h)
				}
			}
		}
		time.Sleep(veilShown)
		mygo.RunOnMain(func() { l.lift(v) })
	}()
}

// faint is the shadow k times as strong.
func (sh shade) faint(k float32) shade {
	sh.ambient, sh.key, sh.rim = sh.ambient*k, sh.key*k, sh.rim*k
	return sh
}
