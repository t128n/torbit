package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func testViewState() *uiState {
	st := newUIState()
	st.test = true
	st.snap.Set(uiSnapshot{
		enrolled:      true,
		installed:     true,
		deviceID:      "dev-1",
		server:        "https://orbit.example.com",
		address:       "inbox@orbit.example.com",
		lastRun:       "2m ago",
		delivered:     142,
		pending:       0,
		skipped:       0,
		mcpAvailable:  true,
		mcpVersion:    "0.3.1",
		outlookAuth:   authAuthenticated,
		outlookDetail: "Connected (v0.3.1)",
	})
	st.checks.Set([]doctorCheck{
		{name: "msoutlook-mcp", level: checkOK, detail: "v0.3.1 (stdio MCP)"},
		{name: "Outlook auth", level: checkOK, detail: "Authenticated"},
	})
	st.logs.Set([]logRow{{index: 0, text: "2026-12-04T14:10:02Z  sweep: seen 4"}})
	return st
}

func TestViewRendersStatusAndTabs(t *testing.T) {
	st := testViewState()
	tester := ui.NewTester(func() { st.view() }, 760, 720)
	defer tester.Close()

	for _, label := range []string{"Delivered", "Sync Now", "Uninstall", "Auto-sync"} {
		if _, ok := tester.Find(label); !ok {
			t.Fatalf("missing %s", label)
		}
	}
	if !tester.Checked("Auto-sync") {
		t.Fatal("auto-sync should start on")
	}
	if err := tester.Click("Auto-sync"); err != nil {
		t.Fatal(err)
	}
	if st.autoSync.Peek() {
		t.Fatal("click must turn auto-sync off")
	}

	st.page.Set("diagnostics")
	if _, ok := tester.Find("Health Checks"); !ok {
		t.Fatal("diagnostics page missing")
	}
	st.page.Set("logs")
	if _, ok := tester.Find("Bridge Log"); !ok {
		t.Fatal("logs page missing")
	}
}

func TestUnenrollNeedsConfirmation(t *testing.T) {
	st := testViewState()
	tester := ui.NewTester(func() { st.view() }, 760, 720)
	defer tester.Close()

	// Unenroll sits at the bottom of the scrolling Status pane.
	tester.Scroll(ui.Point{X: 500, Y: 400}, 0, 1200)
	if err := tester.Click("Unenroll"); err != nil {
		t.Fatal(err)
	}
	if !st.confirmUnenroll.Peek() {
		t.Fatal("first click must ask for confirmation")
	}
	if _, ok := tester.Find("Confirm"); !ok {
		t.Fatal("confirm button missing")
	}
	if err := tester.Click("Confirm"); err != nil {
		t.Fatal(err)
	}
	if st.confirmUnenroll.Peek() {
		t.Fatal("confirm must clear the prompt")
	}
}

func TestUnenrolledShowsEnrollForm(t *testing.T) {
	st := testViewState()
	st.snap.Set(uiSnapshot{outlookAuth: authNotAuthenticated, outlookDetail: "Not signed in", lastRun: "never"})
	tester := ui.NewTester(func() { st.view() }, 760, 720)
	defer tester.Close()

	if _, ok := tester.Find("Connect to Orbit"); !ok {
		t.Fatal("enroll card missing")
	}
	if _, ok := tester.Find("Enroll Device"); !ok {
		t.Fatal("enroll button missing")
	}
}

func TestNoticeBannerShowsAndDismisses(t *testing.T) {
	st := testViewState()
	st.setNotice("Could not reach Orbit", noticeError)
	tester := ui.NewTester(func() { st.view() }, 760, 720)
	defer tester.Close()

	if _, ok := tester.Find("Could not reach Orbit"); !ok {
		t.Fatal("error notice missing")
	}
	if err := tester.Click("Dismiss"); err != nil {
		t.Fatal(err)
	}
	if st.note.Peek().text != "" {
		t.Fatal("dismiss must clear the notice")
	}
}

func TestStatusShowsActionableOutlookSignIn(t *testing.T) {
	st := testViewState()
	st.snap.Set(uiSnapshot{
		enrolled:      true,
		installed:     false,
		deviceID:      "dev-1",
		server:        "https://orbit.example.com",
		address:       "inbox@orbit.example.com",
		lastRun:       "2026-12-04T14:10:02Z",
		mcpAvailable:  true,
		mcpVersion:    "0.3.1",
		outlookAuth:   authNotAuthenticated,
		outlookDetail: "Not signed in",
	})
	tester := ui.NewTester(func() { st.view() }, 760, 720)
	defer tester.Close()

	if _, ok := tester.Find("Outlook is not signed in"); !ok {
		t.Fatal("missing Outlook sign-in headline")
	}
	if _, ok := tester.Find("msoutlook login"); !ok {
		t.Fatal("missing sign-in command")
	}
	if _, ok := tester.Find("Recheck"); !ok {
		t.Fatal("missing Recheck action")
	}
}

type fakeTrayWindow struct {
	visible  bool
	skip     bool
	shows    int
	focuses  int
	restores int
	hides    int
}

func (f *fakeTrayWindow) IsVisible() bool       { return f.visible }
func (f *fakeTrayWindow) Show()                 { f.shows++; f.visible = true }
func (f *fakeTrayWindow) Focus()                { f.focuses++ }
func (f *fakeTrayWindow) Restore()              { f.restores++ }
func (f *fakeTrayWindow) Hide()                 { f.hides++; f.visible = false }
func (f *fakeTrayWindow) SetSkipTaskbar(v bool) { f.skip = v }

func TestMainWindowStartsHiddenOutOfTaskbar(t *testing.T) {
	opts := mainWindowOptions(ui.View(func() {}))
	if !opts.Hidden {
		t.Fatal("main window must start hidden in the tray")
	}
	if !opts.SkipTaskbar {
		t.Fatal("main window must not be in the taskbar while hidden")
	}
}

func TestTrayLifecycleShowsInTaskbarAndHidesToTray(t *testing.T) {
	win := &fakeTrayWindow{skip: true}
	dockShows, dockHides := 0, 0
	lc := &trayLifecycle{
		win:      win,
		dockShow: func() { dockShows++ },
		dockHide: func() { dockHides++ },
	}

	// Normally running: hidden in the tray, out of the taskbar/Dock.
	if !win.skip || win.visible {
		t.Fatal("window should start hidden and out of the taskbar")
	}

	lc.show()
	if win.skip {
		t.Fatal("showing the window must put it in the taskbar")
	}
	if !win.visible || win.shows != 1 || win.focuses != 1 {
		t.Fatalf("show did not show/focus once: %+v", win)
	}
	if dockShows != 1 {
		t.Fatalf("dock show calls = %d, want 1", dockShows)
	}

	// Showing again restores and focuses, without a second taskbar transition.
	lc.show()
	if win.restores != 1 || win.focuses != 2 || win.shows != 1 {
		t.Fatalf("second show: %+v", win)
	}

	lc.hideToTray()
	if win.visible || !win.skip || win.hides != 1 {
		t.Fatalf("closing must hide to tray and remove taskbar entry: %+v", win)
	}
	if dockHides != 1 {
		t.Fatalf("dock hide calls = %d, want 1", dockHides)
	}
}

func TestDisplayLastRunAndParseLogLine(t *testing.T) {
	past := fmtTime(time.Now().Add(-5 * time.Minute))
	if got := displayLastRun(past); got != "5 min ago" {
		t.Fatalf("displayLastRun = %q", got)
	}
	if got := displayLastRun("2m ago"); got != "2m ago" {
		t.Fatalf("fallback displayLastRun = %q", got)
	}
	if got := displayLastRun("never"); got != "never" {
		t.Fatalf("never displayLastRun = %q", got)
	}
	ts, msg := parseLogLine("2026-12-04T14:10:02Z  sweep: seen 4")
	if ts != "2026-12-04T14:10:02Z" || msg != "sweep: seen 4" {
		t.Fatalf("parseLogLine = %q, %q", ts, msg)
	}
	ts, msg = parseLogLine("not a stamped line")
	if ts != "" || msg != "not a stamped line" {
		t.Fatalf("plain parseLogLine = %q, %q", ts, msg)
	}
}
