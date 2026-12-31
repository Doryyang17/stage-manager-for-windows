//go:build windows

package winapi

import (
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	oleacc                        = syscall.NewLazyDLL("oleacc.dll")
	procAccessibleObjectFromPoint = oleacc.NewProc("AccessibleObjectFromPoint")
	procVariantClear              = oleaut32.NewProc("VariantClear")
)

const (
	wmRButtonDown = 0x0204
	wmMButtonDown = 0x0207
	smCxDrag      = 68
	smCyDrag      = 69

	coinitApartmentThreaded = 0x2
	// rpcEChangedMode means the thread already initialized COM in another
	// apartment model; COM calls still succeed on it without calling CoUninitialize.
	rpcEChangedMode int32 = -2147417850

	accGetRole  = 13
	vtI4        = 3
	childIDSelf = 0

	roleWindow = 9
	roleClient = 10
	rolePane   = 16
	roleList   = 33
)

// comVariant matches the 24-byte Windows VARIANT layout on 64-bit Windows.
type comVariant struct {
	vt       uint16
	reserved [3]uint16
	val      int64
	pad      int64
}

// desktopClick holds the lock-free state of the low-level desktop-click
// observer hook. The hook runs on its own thread and never swallows events.
var desktopClick struct {
	fn     atomic.Pointer[func(Point, time.Time)]
	down   atomic.Bool
	downX  atomic.Int32
	downY  atomic.Int32
	downAt atomic.Pointer[time.Time]
	dragX  atomic.Int32
	dragY  atomic.Int32
}

// isDesktopPoint reports whether the window under screen point p belongs to
// the shell desktop (Progman or WorkerW). It uses fast kernel lookups only
// so it is safe on a low-level mouse hook thread.
func isDesktopPoint(p Point) bool {
	r, _, _ := procWindowFromPoint.Call(uintptr(*(*uint64)(unsafe.Pointer(&p))))
	if r == 0 {
		return false
	}
	c := ClassName(Root(HWND(r)))
	return c == "Progman" || c == "WorkerW"
}

// desktopClickEvent updates the press/release state machine and reports when
// a short, non-drag left click completed on the desktop.
func desktopClickEvent(wParam uintptr, pt Point, now time.Time, onDesktop func(Point) bool) (Point, time.Time, bool) {
	switch wParam {
	case wmLButtonDown:
		if onDesktop(pt) {
			t := now
			desktopClick.downX.Store(pt.X)
			desktopClick.downY.Store(pt.Y)
			desktopClick.downAt.Store(&t)
			desktopClick.down.Store(true)
		} else {
			desktopClick.down.Store(false)
		}
	case wmLButtonUp:
		if !desktopClick.down.Swap(false) {
			return Point{}, time.Time{}, false
		}
		dx := pt.X - desktopClick.downX.Load()
		if dx < 0 {
			dx = -dx
		}
		dy := pt.Y - desktopClick.downY.Load()
		if dy < 0 {
			dy = -dy
		}
		tolX := max(desktopClick.dragX.Load(), 4)
		tolY := max(desktopClick.dragY.Load(), 4)
		if dx > tolX || dy > tolY || !onDesktop(pt) {
			return Point{}, time.Time{}, false
		}
		t := desktopClick.downAt.Load()
		if t == nil {
			return Point{}, time.Time{}, false
		}
		return pt, *t, true
	case wmRButtonDown, wmMButtonDown:
		desktopClick.down.Store(false)
	}
	return Point{}, time.Time{}, false
}

var desktopClickCallback = syscall.NewCallback(func(code, wParam uintptr, m *msllHookStruct) uintptr {
	if int32(code) == hcAction && m.Flags&llmhfInjected == 0 {
		if fn := desktopClick.fn.Load(); fn != nil {
			if pt, downAt, ok := desktopClickEvent(wParam, m.Pt, time.Now(), isDesktopPoint); ok {
				(*fn)(pt, downAt)
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, code, wParam, uintptr(unsafe.Pointer(m)))
	return r
})

// HookDesktopClick observes completed left clicks on the desktop (Progman /
// WorkerW) without swallowing any mouse events, calling fn with the release
// point and the button-down timestamp. Drag gestures beyond Windows' drag
// threshold are ignored.
//
// fn runs on the hook thread, with all mouse input waiting: it must return at
// once without locking. Call unhook outside fn.
func HookDesktopClick(fn func(Point, time.Time)) (unhook func(), err error) {
	dx, _, _ := procGetSystemMetrics.Call(smCxDrag)
	dy, _, _ := procGetSystemMetrics.Call(smCyDrag)
	return runHook(whMouseLL, desktopClickCallback, func() {
		desktopClick.down.Store(false)
		desktopClick.downAt.Store(nil)
		desktopClick.dragX.Store(max(int32(dx), 4))
		desktopClick.dragY.Store(max(int32(dy), 4))
		desktopClick.fn.Store(&fn)
	}, func() {
		desktopClick.fn.Store(nil)
		desktopClick.down.Store(false)
		desktopClick.downAt.Store(nil)
	})
}

func isBackgroundRole(vt uint16, role int32) bool {
	return vt == vtI4 && (role == roleList || role == roleClient || role == roleWindow || role == rolePane)
}

// IsDesktopBackground reports whether screen point p lies on empty desktop
// wallpaper rather than on a desktop icon or another window. It performs
// cross-process MSAA hit-testing via oleacc and must be called off both the
// hook thread and the main UI thread.
func IsDesktopBackground(p Point) bool {
	if !isDesktopPoint(p) {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hr) >= 0 {
		defer procCoUninitialize.Call()
	} else if int32(hr) != rpcEChangedMode {
		return false
	}
	var acc *comObject
	var child comVariant
	hr, _, _ = procAccessibleObjectFromPoint.Call(
		uintptr(*(*uint64)(unsafe.Pointer(&p))),
		uintptr(unsafe.Pointer(&acc)),
		uintptr(unsafe.Pointer(&child)),
	)
	if int32(hr) < 0 || acc == nil {
		return false
	}
	defer acc.release()
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&child)))
	// A desktop icon returns a positive 1-based child ID on the FolderView
	// SysListView32; empty wallpaper returns CHILDID_SELF (0).
	if child.vt != vtI4 || int32(child.val) != childIDSelf {
		return false
	}
	var role comVariant
	if acc.call(accGetRole, uintptr(unsafe.Pointer(&child)), uintptr(unsafe.Pointer(&role))) < 0 {
		return false
	}
	defer procVariantClear.Call(uintptr(unsafe.Pointer(&role)))
	return isBackgroundRole(role.vt, int32(role.val))
}
