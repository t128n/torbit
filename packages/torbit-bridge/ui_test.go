package main

import (
	"testing"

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
	tester := ui.NewTester(func() { st.view() }, 560, 620)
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

	st.tab.Set(1)
	if _, ok := tester.Find("Health Checks"); !ok {
		t.Fatal("diagnostics tab missing")
	}
	st.tab.Set(2)
	if _, ok := tester.Find("Bridge Log"); !ok {
		t.Fatal("logs tab missing")
	}
}

func TestUnenrollNeedsConfirmation(t *testing.T) {
	st := testViewState()
	tester := ui.NewTester(func() { st.view() }, 560, 620)
	defer tester.Close()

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
	tester := ui.NewTester(func() { st.view() }, 560, 620)
	defer tester.Close()

	if _, ok := tester.Find("Connect to Orbit"); !ok {
		t.Fatal("enroll card missing")
	}
	if _, ok := tester.Find("Enroll Device"); !ok {
		t.Fatal("enroll button missing")
	}
}
