package app

import (
	"slices"
	"testing"
	"time"

	"github.com/e1roy/stage_manager_for_windows/internal/catalog"
	"github.com/e1roy/stage_manager_for_windows/internal/settings"
	"github.com/e1roy/stage_manager_for_windows/internal/stage"
	"github.com/e1roy/stage_manager_for_windows/internal/winapi"
)

func TestMinimizeTargetOnlyTakesStagedGroup(t *testing.T) {
	var first, other stage.Display
	first.Init("editor", time.Now())
	first.Switch([]string{"editor", "terminal"}, time.Now())
	other.Init("browser", time.Now())
	a := &App{displays: []*display{{model: first}, {model: other}}}
	// Resolve from the cached window's app and display, before the catalog
	// removes the iconic HWND. A window on another stage is not this target.
	d := a.displays[0]
	if got := minimizeNext(d, "editor"); got == nil || len(got) != 0 {
		t.Fatalf("group should leave stage = %v", got)
	}
	if got := minimizeNext(d, "absent"); got != nil {
		t.Fatalf("unstaged app changed stage: %v", got)
	}
	if got := minimizeNext(a.displays[1], "browser"); len(got) != 0 || got == nil {
		t.Fatalf("last app should clear stage: %v", got)
	}
}

func TestMinimizeBringsBackThePreviousStage(t *testing.T) {
	var m stage.Display
	m.Init("old", time.Now())
	m.Switch([]string{"editor"}, time.Now())
	d := &display{model: m}
	if got := minimizeNext(d, "editor"); len(got) != 1 || got[0] != "old" {
		t.Fatalf("minimize should bring back the previous stage, got %v", got)
	}
}

func TestMinimizeLeftToWindowsKeepsItsAnimation(t *testing.T) {
	var m stage.Display
	m.Init("editor", time.Now())
	a := &App{displays: []*display{{mon: winapi.Monitor{Device: "on"}, model: m}}}
	a.settings.HideInactive = true
	if a.calmWanted(catalog.Window{App: "editor"}) {
		t.Fatal("with the window going to the taskbar, its minimize animation plays")
	}
}

func TestClearStagesSkipsEmptyAndDisabledAndDoesNotToggle(t *testing.T) {
	var filled, empty, disabled stage.Display
	filled.Init("editor", time.Now())
	disabled.Init("other", time.Now())
	a := &App{displays: []*display{{mon: winapi.Monitor{Device: "on"}, model: filled}, {mon: winapi.Monitor{Device: "empty"}, model: empty}, {mon: winapi.Monitor{Device: "off"}, model: disabled}}}
	a.settings.Displays = map[string]bool{"off": false}
	got := a.stagesToClear()
	if len(got) != 1 || got[0] != a.displays[0] {
		t.Fatalf("stages to clear = %v", got)
	}
	a.displays[0].model.Switch(nil, time.Now())
	if got = a.stagesToClear(); len(got) != 0 {
		t.Fatalf("second clear should remain empty: %v", got)
	}
}

func TestMinimizeWaitsForNativeIconicTransition(t *testing.T) {
	target := &minimizeTarget{}
	if restore, done := target.observe(false); restore || done {
		t.Fatal("do not switch before native minimize has happened")
	}
	if restore, done := target.observe(true); !restore || done {
		t.Fatal("iconic window must be restored before parking")
	}
	if restore, done := target.observe(false); restore || !done {
		t.Fatal("switch only after the asynchronous restore has completed")
	}
}

func TestClearStagesHonorsStageInFlight(t *testing.T) {
	var model stage.Display
	model.Init("old", time.Now())
	d := &display{mon: winapi.Monitor{Device: "on"}, model: model}
	a := &App{displays: []*display{d}, queued: map[*display]*switchRequest{}}
	a.running = &switchRequest{d: d, next: []string{"new"}}
	if got := a.stagesToClear(); len(got) != 1 || got[0] != d {
		t.Fatalf("incoming stage must be cleared: %v", got)
	}
	a.queued[d] = &switchRequest{d: d, next: nil}
	if got := a.stagesToClear(); len(got) != 0 {
		t.Fatalf("clear already queued must not toggle: %v", got)
	}
}

func TestDesktopShortcutsOnlyTakenWhenStagesCanBeHidden(t *testing.T) {
	a := &App{displays: []*display{{mon: winapi.Monitor{Device: "enabled"}}}}
	if a.wantsWinDesktop() {
		t.Fatal("native shortcuts must work when hideInactive is off")
	}
	a.settings.HideInactive = true
	if !a.wantsWinDesktop() {
		t.Fatal("managed stage should take shortcuts")
	}
	a.settings.Displays = map[string]bool{"enabled": false}
	if a.wantsWinDesktop() {
		t.Fatal("native shortcuts must work with no managed displays")
	}
	a.settings.Displays = nil
	a.quitting = true
	if a.wantsWinDesktop() {
		t.Fatal("native shortcuts must work after shutdown")
	}
}

// The shortcut for exceptions adds the app in front, takes out one that is
// listed, by name or by path, and leaves other windows alone.
func TestExceptionToggled(t *testing.T) {
	a := &App{settings: settings.Default()}
	a.settings.Companions = []string{"game", `d:\tools\paint.exe`}
	a.sortOut([]catalog.Window{{HWND: 1, Exe: `C:\Games\Game.exe`}, {HWND: 2, Exe: `C:\Apps\Notes.exe`}, {HWND: 3}, {HWND: 4, Exe: `D:\Tools\Paint.exe`}})
	for _, c := range []struct {
		name   string
		h      winapi.HWND
		on, ok bool
		want   []string
	}{
		{"managed", 2, true, true, []string{"game", `d:\tools\paint.exe`, "notes"}},
		{"listed by name", 1, false, true, []string{`d:\tools\paint.exe`}},
		{"listed by path", 4, false, true, []string{"game"}},
		{"program unknown", 3, false, false, nil},
		{"not a listed window", 9, false, false, nil},
	} {
		s, on, ok := a.exceptionToggled(c.h)
		if on != c.on || ok != c.ok || !slices.Equal(s.Companions, c.want) {
			t.Errorf("%s: %q on=%v ok=%v, want %q on=%v ok=%v", c.name, s.Companions, on, ok, c.want, c.on, c.ok)
		}
	}
	if len(a.settings.Companions) != 2 {
		t.Errorf("the settings in use changed: %q", a.settings.Companions)
	}
}

// The shortcut for exceptions is the settings' while there is a managed
// display, and nobody's while it is removed, recorded or the app quits.
func TestWantedExceptionKey(t *testing.T) {
	a := &App{settings: settings.Default(), displays: []*display{{mon: winapi.Monitor{Device: "on"}}}}
	if k := a.wantedExceptionKey(); k != settings.DefaultExceptionKey {
		t.Fatalf("by default %q", k)
	}
	a.settings.ExceptionKey = "Ctrl+Alt+E"
	if k := a.wantedExceptionKey(); k != "Ctrl+Alt+E" {
		t.Fatalf("changed, %q", k)
	}
	a.recordingKey = true
	if k := a.wantedExceptionKey(); k != "" {
		t.Fatalf("recording another, %q", k)
	}
	a.recordingKey = false
	a.settings.ExceptionKey = ""
	if k := a.wantedExceptionKey(); k != "" {
		t.Fatalf("removed, %q", k)
	}
	a.settings = settings.Default()
	a.settings.Displays = map[string]bool{"on": false}
	if k := a.wantedExceptionKey(); k != "" {
		t.Fatalf("with no managed display, %q", k)
	}
	a.settings.Displays, a.quitting = nil, true
	if k := a.wantedExceptionKey(); k != "" {
		t.Fatalf("quitting, %q", k)
	}
}

func TestDesktopClickHookOnlyTakenWhenOptedIn(t *testing.T) {
	a := &App{
		settings: settings.Default(),
		displays: []*display{{mon: winapi.Monitor{Device: "one"}}},
	}
	if a.wantsDesktopClick() {
		t.Fatal("hook taken while clickDesktopRestores is off")
	}
	a.settings.ClickDesktopRestores = true
	if !a.wantsDesktopClick() {
		t.Fatal("hook not taken when hide, clear and restore are all on")
	}
	a.settings.ClickDesktopClears = false
	if a.wantsDesktopClick() {
		t.Fatal("hook taken while clickDesktopClears is off")
	}
	a.settings.ClickDesktopClears = true
	a.settings.HideInactive = false
	if a.wantsDesktopClick() {
		t.Fatal("hook taken while hideInactive is off")
	}
	a.settings.HideInactive = true
	a.settings.Displays = map[string]bool{"one": false}
	if a.wantsDesktopClick() {
		t.Fatal("hook taken with no managed display")
	}
	a.settings.Displays, a.quitting = nil, true
	if a.wantsDesktopClick() {
		t.Fatal("hook still taken after quitting")
	}
}

func TestDesktopClickClearsAndRestoresOnSecondClick(t *testing.T) {
	t0 := time.Now()
	var m stage.Display
	m.Init("editor", t0)
	d := &display{mon: winapi.Monitor{Device: "one"}, model: m}
	a := &App{
		ready:    true,
		settings: settings.Default(),
		displays: []*display{d},
	}
	a.settings.ClickDesktopRestores = true

	// Non-empty stage: a click on empty wallpaper clears it.
	clear, restore := a.desktopAction(d, t0.Add(time.Second))
	if !clear || len(restore) != 0 {
		t.Fatalf("non-empty stage: clear=%v restore=%v, want clear=true", clear, restore)
	}

	// Commit a desktop clear at t1: releasing the same click (downAt < t1) must
	// not immediately restore.
	t1 := t0.Add(2 * time.Second)
	(&switchRequest{d: d, next: nil, desktopClear: true}).commit(t1)
	if !d.desktopCleared || !d.model.Empty() {
		t.Fatalf("after clear commit: desktopCleared=%v empty=%v", d.desktopCleared, d.model.Empty())
	}
	clear, restore = a.desktopAction(d, t1.Add(-10*time.Millisecond))
	if clear || len(restore) != 0 {
		t.Fatalf("clearing click release acted: clear=%v restore=%v", clear, restore)
	}

	// A subsequent click on empty wallpaper restores the previous stage.
	clear, restore = a.desktopAction(d, t1.Add(100*time.Millisecond))
	if clear || !slices.Equal(restore, []string{"editor"}) {
		t.Fatalf("second click: clear=%v restore=%v, want [editor]", clear, restore)
	}

	// Once restored (or switched any other way), desktopCleared resets.
	t2 := t1.Add(200 * time.Millisecond)
	(&switchRequest{d: d, next: restore}).commit(t2)
	if d.desktopCleared {
		t.Fatal("desktopCleared stayed set after restore commit")
	}

	// A clear from Win+D (desktopClear=false) must not mark desktopCleared.
	(&switchRequest{d: d, next: nil}).commit(t2.Add(time.Second))
	clear, restore = a.desktopAction(d, t2.Add(2*time.Second))
	if clear || len(restore) != 0 {
		t.Fatalf("non-desktop clear restored: clear=%v restore=%v", clear, restore)
	}
}
