//go:build windows

package winapi

import (
	"testing"
	"time"
	"unsafe"
)

func resetDesktopClick(t *testing.T, dragX, dragY int32) {
	t.Helper()
	desktopClick.down.Store(false)
	desktopClick.downX.Store(0)
	desktopClick.downY.Store(0)
	desktopClick.downAt.Store(nil)
	desktopClick.dragX.Store(dragX)
	desktopClick.dragY.Store(dragY)
	t.Cleanup(func() {
		desktopClick.down.Store(false)
		desktopClick.downAt.Store(nil)
	})
}

func TestComVariantSize(t *testing.T) {
	if got := unsafe.Sizeof(comVariant{}); got != 24 {
		t.Fatalf("comVariant size = %d, want 24", got)
	}
}

func TestDesktopClickEventSimpleClick(t *testing.T) {
	resetDesktopClick(t, 4, 4)
	t0 := time.Now()
	always := func(Point) bool { return true }
	if _, _, ok := desktopClickEvent(wmLButtonDown, Point{100, 200}, t0, always); ok {
		t.Fatal("mouse down must not fire")
	}
	pt, downAt, ok := desktopClickEvent(wmLButtonUp, Point{102, 198}, t0.Add(50*time.Millisecond), always)
	if !ok || pt != (Point{102, 198}) || !downAt.Equal(t0) {
		t.Fatalf("got pt=%v downAt=%v ok=%v", pt, downAt, ok)
	}
	// A stray mouse up without a matching down must not fire.
	if _, _, ok := desktopClickEvent(wmLButtonUp, Point{102, 198}, t0.Add(60*time.Millisecond), always); ok {
		t.Fatal("stray mouse up fired")
	}
}

func TestDesktopClickEventRejectsDragAndOffDesktop(t *testing.T) {
	resetDesktopClick(t, 4, 4)
	t0 := time.Now()
	always := func(Point) bool { return true }
	// Dragging a selection box exceeds the drag threshold.
	desktopClickEvent(wmLButtonDown, Point{100, 200}, t0, always)
	if _, _, ok := desktopClickEvent(wmLButtonUp, Point{120, 200}, t0.Add(50*time.Millisecond), always); ok {
		t.Fatal("drag gesture fired as click")
	}
	// Press started off the desktop must not fire even if released over desktop.
	desktopClickEvent(wmLButtonDown, Point{100, 200}, t0, func(Point) bool { return false })
	if _, _, ok := desktopClickEvent(wmLButtonUp, Point{100, 200}, t0.Add(50*time.Millisecond), always); ok {
		t.Fatal("press started off desktop fired")
	}
	// Press started on desktop but released off desktop must not fire.
	desktopClickEvent(wmLButtonDown, Point{100, 200}, t0, always)
	if _, _, ok := desktopClickEvent(wmLButtonUp, Point{100, 200}, t0.Add(50*time.Millisecond), func(Point) bool { return false }); ok {
		t.Fatal("release off desktop fired")
	}
	// Right-click mid-press cancels pending left press.
	desktopClickEvent(wmLButtonDown, Point{100, 200}, t0, always)
	desktopClickEvent(wmRButtonDown, Point{100, 200}, t0.Add(10*time.Millisecond), always)
	if _, _, ok := desktopClickEvent(wmLButtonUp, Point{100, 200}, t0.Add(50*time.Millisecond), always); ok {
		t.Fatal("cancelled press fired")
	}
}

func TestIsBackgroundRole(t *testing.T) {
	for _, role := range []int32{roleList, roleClient, roleWindow, rolePane} {
		if !isBackgroundRole(vtI4, role) {
			t.Errorf("role %d should count as desktop background", role)
		}
	}
	const roleListItem = 34
	if isBackgroundRole(vtI4, roleListItem) {
		t.Fatal("list item role must not count as desktop background")
	}
	if isBackgroundRole(0, roleList) {
		t.Fatal("non-VT_I4 variant must not count as desktop background")
	}
}
