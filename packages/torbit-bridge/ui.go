package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// uiSnapshot is what the Status page shows. It is comparable so that a signal
// holding it wakes only when something actually changed.
type uiSnapshot struct {
	enrolled      bool
	installed     bool
	deviceID      string
	server        string
	address       string
	lastRun       string
	delivered     int
	skipped       int
	pending       int
	mcpAvailable  bool
	mcpVersion    string
	outlookAuth   authStatus
	outlookDetail string
}

func (s uiSnapshot) ready() bool {
	return s.enrolled && s.mcpAvailable && s.outlookAuth == authAuthenticated
}

type logRow struct {
	index int
	text  string
}

type updateView struct {
	kind    updateViewKind
	version string
	detail  string
}

type updateViewKind int

const (
	updateIdle updateViewKind = iota
	updateChecking
	uiUpToDate
	uiAvailable
	updateUpgrading
	updateUpgraded
	updateError
)

type noticeKind int

const (
	noticeInfo noticeKind = iota
	noticeSuccess
	noticeError
)

type noticeView struct {
	text string
	kind noticeKind
}

type uiCommandKind int

const (
	cmdRefresh uiCommandKind = iota
	cmdSync
	cmdEnroll
	cmdUnenrollLocal
	cmdInstall
	cmdUninstall
	cmdCheckForUpdates
	cmdUpgradeNow
)

type uiCommand struct {
	kind      uiCommandKind
	server    string
	workspace string
	token     string
	name      string
}

type uiState struct {
	snap            *ui.Signal[uiSnapshot]
	checks          *ui.Signal[[]doctorCheck]
	logs            *ui.Signal[[]logRow]
	note            *ui.Signal[noticeView]
	busy            *ui.Signal[bool]
	update          *ui.Signal[updateView]
	page            *ui.Signal[string]
	autoSync        *ui.Signal[bool]
	launchAtLogin   *ui.Signal[bool]
	confirmUnenroll *ui.Signal[bool]
	fieldServer     *ui.Signal[string]
	fieldWorkspace  *ui.Signal[string]
	fieldToken      *ui.Signal[string]
	fieldName       *ui.Signal[string]

	ctx       *ui.Context
	cmds      chan uiCommand
	startOnce sync.Once
	stopOnce  sync.Once
	stopCh    chan struct{}
	mcp       *mcpSession
	autoFlag  atomic.Bool
	test      bool

	window *mygo.Window
	shell  *trayLifecycle
	tray   *mygo.Tray
}

func newUIState() *uiState {
	st := &uiState{
		snap:            ui.NewSignal(uiSnapshot{}),
		checks:          ui.NewSignalFunc([]doctorCheck{}, equalChecks),
		logs:            ui.NewSignalFunc([]logRow{}, equalLogs),
		note:            ui.NewSignal(noticeView{}),
		busy:            ui.NewSignal(false),
		update:          ui.NewSignal(updateView{kind: updateIdle}),
		page:            ui.NewSignal("status"),
		autoSync:        ui.NewSignal(true),
		launchAtLogin:   ui.NewSignal(false),
		confirmUnenroll: ui.NewSignal(false),
		fieldServer:     ui.NewSignal(""),
		fieldWorkspace:  ui.NewSignal(""),
		fieldToken:      ui.NewSignal(""),
		fieldName:       ui.NewSignal(""),
		cmds:            make(chan uiCommand, 8),
		stopCh:          make(chan struct{}),
		mcp:             newMCPSession(120 * time.Second),
	}
	st.autoFlag.Store(true)
	return st
}

func (st *uiState) stop() {
	st.stopOnce.Do(func() { close(st.stopCh) })
	st.mcp.shutdown()
}

func equalChecks(a, b []doctorCheck) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalLogs(a, b []logRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func localFastSnapshot() uiSnapshot {
	st := getStatus()
	lastRun := "never"
	if st.enrolled {
		lastRun = st.lastRun
	}
	return uiSnapshot{
		enrolled:      st.enrolled,
		installed:     isInstalled(),
		deviceID:      st.deviceID,
		server:        st.server,
		address:       st.address,
		lastRun:       lastRun,
		delivered:     st.delivered,
		skipped:       st.skipped,
		pending:       st.pending,
		outlookAuth:   authUnknown,
		outlookDetail: "Checking msoutlook-mcp...",
	}
}

func (st *uiState) logRows() []logRow {
	lines := readRecentLogs(20)
	rows := make([]logRow, len(lines))
	for i, l := range lines {
		rows[i] = logRow{index: i, text: l}
	}
	return rows
}

func (st *uiState) start() {
	st.startOnce.Do(func() {
		st.ctx = ui.Current()
		if st.test {
			return
		}
		ui.Watch(func() bool { return st.autoSync.Get() }, func(on, _ bool) {
			st.autoFlag.Store(on)
		})
		go st.worker()
	})
}

func (st *uiState) post(fn func()) {
	ctx := st.ctx
	if ctx == nil {
		return
	}
	ctx.Post(fn)
}

func (st *uiState) setNotice(text string, kind noticeKind) {
	st.note.Set(noticeView{text: text, kind: kind})
}

func (st *uiState) clearNotice() {
	st.note.Set(noticeView{})
}

func (st *uiState) postNotice(text string, kind noticeKind) {
	st.post(func() { st.setNotice(text, kind) })
}

func (st *uiState) worker() {
	defer st.mcp.shutdown()
	h, err := newHTTPClient()
	if err != nil {
		st.postNotice("HTTP client error: "+err.Error(), noticeError)
		return
	}
	st.refresh(h)
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-st.stopCh:
			return
		case cmd := <-st.cmds:
			st.runCommand(h, cmd)
			st.post(func() { st.busy.Set(false) })
		case <-ticker.C:
			if st.autoFlag.Load() {
				if msg, ok := st.syncNow(h); ok {
					st.setSnapshot(h, noticeView{text: msg, kind: noticeSuccess})
				}
			}
		}
	}
}

func (st *uiState) runCommand(h *httpClient, cmd uiCommand) {
	switch cmd.kind {
	case cmdRefresh:
		st.refresh(h)
	case cmdSync:
		msg, ok := st.syncNow(h)
		if !ok {
			return
		}
		st.setSnapshot(h, noticeView{text: msg, kind: noticeSuccess})
	case cmdEnroll:
		keys, err := openFileKeyStore()
		if err != nil {
			st.postNotice(err.Error(), noticeError)
			return
		}
		cred := credential{kind: credentialSession, value: cmd.token}
		if strings.HasPrefix(cmd.token, "orb_") {
			cred.kind = credentialAPI
		}
		var name *string
		if cmd.name != "" {
			name = &cmd.name
		}
		cfg, err := enroll(h, keys, cmd.server, cmd.workspace, name, cred, true)
		if err != nil {
			st.setSnapshot(h, noticeView{text: err.Error(), kind: noticeError})
		} else {
			st.setSnapshot(h, noticeView{text: "Enrolled " + cfg.DeviceID, kind: noticeSuccess})
		}
	case cmdUnenrollLocal:
		keys, err := openFileKeyStore()
		if err != nil {
			st.postNotice(err.Error(), noticeError)
			return
		}
		if err := revoke(h, keys, nil, true); err != nil {
			st.setSnapshot(h, noticeView{text: err.Error(), kind: noticeError})
			return
		}
		st.setSnapshot(h, noticeView{text: "Local enrollment removed", kind: noticeSuccess})
		st.mcp.reset()
	case cmdInstall:
		dest, err := installSelf()
		if err != nil {
			st.setSnapshot(h, noticeView{text: err.Error(), kind: noticeError})
		} else {
			st.setSnapshot(h, noticeView{text: "Installed to " + dest, kind: noticeSuccess})
		}
	case cmdUninstall:
		if err := uninstallSelf(); err != nil {
			st.setSnapshot(h, noticeView{text: err.Error(), kind: noticeError})
		} else {
			st.setSnapshot(h, noticeView{text: "Uninstalled auto-start and binary", kind: noticeSuccess})
		}
	case cmdCheckForUpdates:
		st.checkUpdates(h)
	case cmdUpgradeNow:
		st.upgradeNow(h)
	}
}

func (st *uiState) snapshotWith(h *httpClient, msg noticeView) uiSnapshot {
	snap := localFastSnapshot()
	health := st.mcp.health()
	snap.mcpAvailable = health.available
	snap.mcpVersion = health.version
	snap.outlookAuth = health.authStatus
	if !health.available {
		snap.outlookDetail = health.err
		if snap.outlookDetail == "" {
			snap.outlookDetail = "msoutlook-mcp not found"
		}
	} else {
		switch health.authStatus {
		case authAuthenticated:
			snap.outlookDetail = "Connected (v" + snap.mcpVersion + ")"
		case authNeedsRefresh:
			snap.outlookDetail = "Session present (will refresh)"
		case authNotAuthenticated:
			snap.outlookDetail = "Not signed in"
		default:
			snap.outlookDetail = "Unavailable"
		}
	}
	checks := diagnoseWithHealth(h, health)
	rows := st.logRows()
	st.post(func() {
		st.snap.Set(snap)
		st.checks.Set(checks)
		st.logs.Set(rows)
		st.note.Set(msg)
		if st.tray != nil {
			st.tray.SetToolTip(trayTooltip(snap))
		}
	})
	return snap
}

func (st *uiState) refresh(h *httpClient) {
	st.snapshotWith(h, noticeView{})
}

func (st *uiState) setSnapshot(h *httpClient, msg noticeView) {
	st.snapshotWith(h, msg)
}

func (st *uiState) syncNow(h *httpClient) (string, bool) {
	cfg, err := readConfig()
	if err != nil || cfg == nil {
		st.postNotice("Not enrolled", noticeError)
		return "", false
	}
	keys, err := openFileKeyStore()
	if err != nil {
		st.postNotice(err.Error(), noticeError)
		return "", false
	}
	signer, err := keys.open(cfg.KeyName)
	if err != nil {
		st.postNotice(err.Error(), noticeError)
		return "", false
	}
	adapter, mcpErr := st.mcp.adapter()
	if mcpErr != nil {
		st.postNotice(mcpErr.message, noticeError)
		return "", false
	}
	eng := newEngine(h, cfg, signer, adapter)
	eng.adapterProvider = func() (outlookAdapter, *mcpError) { return st.mcp.adapter() }
	res, sweepErr := eng.runOnce()
	if sweepErr != nil || !adapter.client.alive() {
		st.mcp.drop(adapter.client)
	}
	if sweepErr != nil {
		st.postNotice(sweepErr.Error(), noticeError)
		return "", false
	}
	msg := fmt.Sprintf("Delivered %d, pending %d", res.delivered, res.pending)
	return msg, true
}

func (st *uiState) checkUpdates(h *httpClient) {
	st.post(func() {
		st.update.Set(updateView{kind: updateChecking})
		st.setNotice("Checking for updates...", noticeInfo)
	})
	out, err := checkForUpdates(h, nil, nil)
	if err != nil {
		st.post(func() {
			st.update.Set(updateView{kind: updateError, detail: err.Error()})
			st.setNotice(err.Error(), noticeError)
		})
		return
	}
	switch out.kind {
	case checkUpToDate:
		msg := "Up to date (v" + out.current + ")"
		st.post(func() {
			st.update.Set(updateView{kind: uiUpToDate, version: out.current})
			st.setNotice(msg, noticeSuccess)
		})
	case checkAvailable:
		msg := "Update available: v" + out.release.version
		st.post(func() {
			st.update.Set(updateView{kind: uiAvailable, version: out.release.version, detail: out.release.tagName})
			st.setNotice(msg, noticeInfo)
		})
	case checkOlderTarget:
		msg := "Up to date (v" + out.current + ")"
		st.post(func() {
			st.update.Set(updateView{kind: uiUpToDate, version: out.current})
			st.setNotice(msg, noticeSuccess)
		})
	}
}

func (st *uiState) upgradeNow(h *httpClient) {
	out, err := runUpgrade(h, upgradeOptions{})
	if err != nil {
		st.post(func() {
			st.update.Set(updateView{kind: updateError, detail: err.Error()})
			st.setNotice(err.Error(), noticeError)
		})
		return
	}
	switch out.kind {
	case upgradeUpgraded:
		msg := "Upgraded to v" + out.to + "; restart Torbit Bridge to apply"
		st.post(func() {
			st.update.Set(updateView{kind: updateUpgraded, version: out.to})
			st.setNotice(msg, noticeSuccess)
		})
	case upgradeAlreadyOnVersion:
		msg := "Already on v" + out.version
		st.post(func() {
			st.update.Set(updateView{kind: uiUpToDate, version: out.version})
			st.setNotice(msg, noticeSuccess)
		})
	}
}

func (st *uiState) submitEnroll() {
	server := strings.TrimSpace(st.fieldServer.Peek())
	workspace := strings.TrimSpace(st.fieldWorkspace.Peek())
	token := strings.TrimSpace(st.fieldToken.Peek())
	name := strings.TrimSpace(st.fieldName.Peek())
	if server == "" || workspace == "" || token == "" {
		st.setNotice("Server URL, Workspace ID, and Token are required", noticeError)
		return
	}
	st.startAction(uiCommand{kind: cmdEnroll, server: server, workspace: workspace, token: token, name: name}, "Enrolling device...")
}

func (st *uiState) sendCommand(cmd uiCommand) bool {
	select {
	case st.cmds <- cmd:
		return true
	default:
		return false
	}
}

func (st *uiState) startAction(cmd uiCommand, msg string) {
	if !st.sendCommand(cmd) {
		st.setNotice("Busy; try again in a moment", noticeError)
		return
	}
	st.busy.Set(true)
	st.setNotice(msg, noticeInfo)
}

func (st *uiState) showWindow() {
	if st.shell != nil {
		st.shell.show()
		return
	}
	if st.window == nil {
		return
	}
	st.window.Show()
	st.window.Focus()
}

// mainWindowOptions creates the main window hidden and out of the taskbar.
// The window and the Dock icon appear only when trayLifecycle.show opens it,
// and disappear again when it closes to the tray.
func mainWindowOptions(content mygo.Content) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:           "Torbit Mail Bridge",
		Width:           760,
		Height:          720,
		MinWidth:        640,
		MinHeight:       600,
		StateKey:        "main",
		Hidden:          true,
		SkipTaskbar:     true,
		TitleBarStyle:   mygo.TitleBarHiddenInset,
		Vibrancy:        mygo.VibrancySidebar,
		BackgroundColor: "light-dark(#ffffff, #18181b)",
		Content:         content,
	}
}

// trayLifecycle owns the "hidden in the tray, visible on the taskbar only
// while the window is open" behavior. It is separated from the concrete
// window so tests can drive it.
type trayWindow interface {
	IsVisible() bool
	Show()
	Focus()
	Restore()
	Hide()
	SetSkipTaskbar(bool)
}

type trayLifecycle struct {
	win      trayWindow
	dockShow func()
	dockHide func()
}

func (l *trayLifecycle) show() {
	if l.win == nil {
		return
	}
	if l.win.IsVisible() {
		if l.dockShow != nil {
			l.dockShow()
		}
		l.win.Restore()
		l.win.Focus()
		return
	}
	l.win.SetSkipTaskbar(false)
	l.win.Show()
	if l.dockShow != nil {
		l.dockShow()
	}
	l.win.Focus()
}

func (l *trayLifecycle) hideToTray() {
	if l.win == nil {
		return
	}
	l.win.Hide()
	l.win.SetSkipTaskbar(true)
	if l.dockHide != nil {
		l.dockHide()
	}
}

func runUI() {
	mygo.App.SetName("Torbit Mail Bridge")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	// Start as a tray app: no Dock icon on macOS and no taskbar button until
	// the window is actually shown.
	mygo.App.Dock.Hide()
	st := newUIState()
	quitting := atomic.Bool{}

	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { quitting.Store(true) })
	mygo.App.OnQuit(func() { st.stop() })
	mygo.App.OnQuitCanceled(func() { quitting.Store(false) })
	mygo.App.OnSecondInstance(func([]string, string) { st.showWindow() })
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			st.showWindow()
		}
	})

	mygo.App.WhenReady(func() {
		st.snap.Set(localFastSnapshot())
		st.logs.Set(st.logRows())
		st.launchAtLogin.Set(mygo.App.OpenAtLogin())
		st.window = mygo.NewWindow(mainWindowOptions(ui.View(func() {
			st.start()
			st.view()
		})))
		st.shell = &trayLifecycle{
			win:      st.window,
			dockShow: mygo.App.Dock.Show,
			dockHide: mygo.App.Dock.Hide,
		}
		st.window.OnClose(func(e *mygo.CloseEvent) {
			if quitting.Load() {
				return
			}
			e.PreventDefault()
			st.shell.hideToTray()
		})

		menu := mygo.NewMenu([]*mygo.MenuItem{
			{ID: "show", Label: "Show Torbit Bridge", Click: func(*mygo.MenuItem, *mygo.Window) { st.showWindow() }},
			{ID: "sync", Label: "Sync Now", Click: func(*mygo.MenuItem, *mygo.Window) {
				st.startAction(uiCommand{kind: cmdSync}, "Syncing...")
			}},
			mygo.Separator(),
			{ID: "quit", Label: "Quit", Click: func(*mygo.MenuItem, *mygo.Window) {
				quitting.Store(true)
				st.stop()
				mygo.App.Quit()
			}},
		})
		icon, err := trayIconPNG()
		if err == nil {
			st.tray, _ = mygo.NewTray(mygo.TrayOptions{
				ID:             "dev.torbit.bridge",
				Icon:           icon,
				IconIsTemplate: true,
				ToolTip:        trayTooltip(st.snap.Peek()),
				Menu:           menu,
			})
			if st.tray != nil {
				st.tray.OnClick(func() { st.showWindow() })
			}
		}
	})

	if err := mygo.App.Run(); err != nil {
		fmt.Println("torbit-bridge:", err)
	}
	st.stop()
}

// trayIconPNG draws the same 16x16 envelope the Rune tray icon had: a border,
// two diagonals and a center line, white on transparent.
func trayIconPNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	white := color.RGBA{255, 255, 255, 255}
	for y := 3; y <= 12; y++ {
		for x := 1; x <= 14; x++ {
			border := y == 3 || y == 12 || x == 1 || x == 14
			diagL := y >= 4 && y <= 8 && x == y-2
			diagR := y >= 4 && y <= 8 && x == 17-y
			center := y == 8 && (x == 7 || x == 8)
			if border || diagL || diagR || center {
				img.SetRGBA(x, y, white)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Native app chrome: hidden title bar with a sidebar material on macOS and
// Windows 11, immediate system theme and accent following.

var (
	iconMail        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="20" height="16" x="2" y="4" rx="2"/><path d="m22 7-8.97 5.7a1.94 1.94 0 0 1-2.06 0L2 7"/></svg>`))
	iconActivity    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 12h-4l-3 9L9 3l-3 9H2"/></svg>`))
	iconShield      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg>`))
	iconLogs        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01"/></svg>`))
	iconRefresh     = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/></svg>`))
	iconCheckCircle = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21.801 10A10 10 0 1 1 17 3.335"/><path d="m9 11 3 3L22 4"/></svg>`))
	iconAlert       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3"/><path d="M12 9v4"/><path d="M12 17h.01"/></svg>`))
	iconInfo        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 16v-4M12 8h.01"/></svg>`))
	iconX           = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M18 6 6 18M6 6l12 12"/></svg>`))
	iconDownload    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" x2="12" y1="15" y2="3"/></svg>`))
	iconLogin       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h4a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2h-4"/><polyline points="10 17 15 12 10 7"/><line x1="15" x2="3" y1="12" y2="12"/></svg>`))
	iconUserX       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><line x1="17" x2="22" y1="8" y2="13"/><line x1="22" x2="17" y1="8" y2="13"/></svg>`))
	iconServer      = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="20" height="8" x="2" y="2" rx="2" ry="2"/><rect width="20" height="8" x="2" y="14" rx="2" ry="2"/><line x1="6" x2="6.01" y1="6" y2="6"/><line x1="6" x2="6.01" y1="18" y2="18"/></svg>`))
	iconClock       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/></svg>`))
	iconKey         = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z"/><circle cx="16.5" cy="7.5" r=".5" fill="currentColor"/></svg>`))
	iconCopy        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>`))
)

type tone int

const (
	toneNeutral tone = iota
	toneAccent
	toneSuccess
	toneWarning
	toneDanger
)

func toneFG(t tone) s.Color {
	switch t {
	case toneAccent:
		return s.Palette.Accent
	case toneSuccess:
		return s.Palette.Success
	case toneWarning:
		return s.Palette.Warning
	case toneDanger:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func authTone(auth authStatus) tone {
	switch auth {
	case authAuthenticated:
		return toneSuccess
	case authNeedsRefresh:
		return toneWarning
	case authNotAuthenticated:
		return toneDanger
	default:
		return toneDanger
	}
}

func checkTone(level checkLevel) tone {
	switch level {
	case checkOK:
		return toneSuccess
	case checkWarn:
		return toneWarning
	default:
		return toneDanger
	}
}

type statusSummary struct {
	tone    tone
	title   string
	detail  string
	command string
	ready   bool
}

func summarize(snap uiSnapshot) statusSummary {
	if !snap.enrolled {
		if snap.mcpAvailable && snap.outlookAuth == authAuthenticated {
			return statusSummary{
				tone:   toneAccent,
				title:  "Connect to Orbit",
				detail: "Outlook is ready. Enroll this computer with Orbit to start delivering mail.",
			}
		}
		return statusSummary{
			tone:   toneWarning,
			title:  "Set up Torbit Bridge",
			detail: "Finish the steps below to connect Outlook and enroll this computer with Orbit.",
		}
	}
	if !snap.mcpAvailable {
		detail := "Install msoutlook-mcp 0.3.0 or newer, then sign in to Outlook."
		if snap.outlookDetail != "" {
			detail = snap.outlookDetail
		}
		return statusSummary{
			tone:   toneDanger,
			title:  "Outlook connector unavailable",
			detail: detail,
		}
	}
	switch snap.outlookAuth {
	case authAuthenticated:
		return statusSummary{
			tone:   toneSuccess,
			title:  "Connected and syncing",
			detail: "Outlook is signed in and this device is enrolled with Orbit.",
			ready:  true,
		}
	case authNeedsRefresh:
		return statusSummary{
			tone:    toneWarning,
			title:   "Outlook session needs a refresh",
			detail:  "It refreshes automatically on the next sync. If it does not, run:",
			command: "msoutlook login",
		}
	case authNotAuthenticated:
		return statusSummary{
			tone:    toneDanger,
			title:   "Outlook is not signed in",
			detail:  "Run this command to sign in to Outlook, then recheck:",
			command: "msoutlook login",
		}
	default:
		return statusSummary{
			tone:   toneWarning,
			title:  "Outlook status unavailable",
			detail: "msoutlook-mcp did not report a sign-in status. Recheck in a moment.",
		}
	}
}

func trayTooltip(snap uiSnapshot) string {
	return "Torbit Bridge — " + summarize(snap).title
}

func displayLastRun(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "never" {
		return "never"
	}
	t := parseTime(&raw)
	if t == nil {
		return raw
	}
	d := time.Since(*t)
	if d < 0 {
		return "just now"
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d d ago", int(d.Hours()/24))
	}
}

func parseLogLine(line string) (string, string) {
	if i := strings.Index(line, "  "); i > 0 {
		timestamp := line[:i]
		if len(timestamp) >= 19 && strings.Contains(timestamp, "T") && strings.HasSuffix(timestamp, "Z") {
			return timestamp, line[i+2:]
		}
	}
	return "", line
}

func installLocationText() string {
	path, err := installedExePath()
	if err != nil {
		return "the user bin folder"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(path, home); ok {
			return "~" + rest
		}
	}
	return path
}

var (
	rootLayoutStyle = s.Of(
		s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch),
	)
	sidebarStyle = s.Of(
		s.Width(196), s.NoShrink(true), s.Direction(s.Vertical),
		s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border),
	)
	mainStyle       = s.Of(s.Grow(1), s.MinWidth(0), s.Direction(s.Vertical), s.Background(s.Palette.Background))
	scrollBodyStyle = s.Of(s.Width(s.Fill), s.Padding(16, 20, 20, 20), s.Gap(14))
	contentColStyle = s.Of(s.Width(s.Fill), s.Gap(14))
	cardStyle       = s.Of(
		s.Width(s.Fill), s.Padding(12, 14), s.Gap(10),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	panelStyle = s.Of(
		s.Width(s.Fill), s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	cardTitleStyle    = s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	subtitleStyle     = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.35))
	hintStyle         = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.35))
	sectionLabelStyle = s.Of(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted))
	rowBetweenStyle   = s.Of(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center), s.Justify(s.SpaceBetween))
	rowCenterStyle    = s.Of(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center))
	colGrowStyle      = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(1))
	rowIconStyle      = s.Of(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
	statusDotStyle    = s.Of(s.Width(7), s.Height(7), s.Radius(999), s.NoShrink(true))
	inputStyle        = s.Of(s.Width(s.Fill), s.Background(s.Palette.Background))
	logRowStyle       = s.Of(
		s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Start),
		s.Padding(6, 10),
	)
)

func card(fn func()) ui.Element {
	return ui.Column().Style(cardStyle).Children(fn)
}

// statusLabel is the compact native status indicator: a colored dot and a
// plain secondary label, instead of a web-style pill badge.
func statusLabel(text string, t tone) ui.Element {
	return ui.Row().Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
		ui.Box().Style(statusDotStyle, s.Background(toneFG(t)))
		ui.Text(text).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}

func buttonWithIcon(label string, icon *ui.SVG, primary bool, onClick func()) ui.Element {
	var el ui.Element
	if primary {
		el = ui.PrimaryButton("").Label(label)
	} else {
		el = ui.Button("").Label(label)
	}
	el.OnClick(onClick)
	el.Children(func() {
		ui.Icon(icon).Style(s.Width(14), s.Height(14), s.NoShrink(true))
		ui.Text(label).Style(s.NoWrap(true))
	})
	return el
}

func (st *uiState) view() {
	st.start()
	c := ui.Current()
	bar := c.TitleBar()
	vibrant := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background))
	}))

	ui.Row().Style(rootLayoutStyle).Children(func() {
		st.sidebar(bar, vibrant)
		ui.Column().Style(mainStyle).Children(func() {
			st.toolbar(bar)
			ui.Show(func() bool { return st.busy.Get() }, func() {
				ui.ProgressBar(-1.0).Style(s.Width(s.Fill), s.Height(2), s.Radius(0)).Label("Working")
			})
			st.noticeBanner()
			ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(scrollBodyStyle).Children(func() {
					ui.Show(func() bool { return st.page.Get() == "status" }, st.statusPane)
					ui.Show(func() bool { return st.page.Get() == "diagnostics" }, st.diagnosticsPane)
					ui.Show(func() bool { return st.page.Get() == "logs" }, st.logsPane)
				})
			})
		})
	})
}

func (st *uiState) sidebar(bar ui.Reader[ui.TitleBar], vibrant ui.Reader[bool]) {
	ui.Column().Style(sidebarStyle, s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Background(s.Palette.Surface)
	})).Children(func() {
		// Let the window be dragged from the empty sidebar chrome and leave
		// room for the native window controls.
		ui.Box().DragWindow().Style(s.Dynamic(func() s.Attr {
			b := bar.Get()
			return s.Of(s.Width(s.Fill), s.Height(max(b.Bottom, 44)))
		}))
		ui.Row().DragWindow().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Padding(2, 10)).Children(func() {
			ui.Icon(iconMail).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Accent), s.NoShrink(true))
			ui.Text("Torbit Mail Bridge").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.SingleLine(true))
		})
		ui.Sidebar(st.page, func() {
			ui.SidebarItem("status", iconActivity, "Status")
			ui.SidebarItem("diagnostics", iconShield, "Diagnostics").Children(func() {
				ui.Show(func() bool { return issueCount(st.checks.Get()) > 0 }, func() {
					ui.Badge(func() string { return fmt.Sprint(issueCount(st.checks.Get())) })
				})
			})
			ui.SidebarItem("logs", iconLogs, "Logs")
		}).Label("Sections").Style(s.Grow(1), s.Width(s.Fill), s.Dynamic(func() s.Attr {
			if vibrant.Get() {
				return s.Background(s.Transparent)
			}
			return s.Attr{}
		}))
		ui.Divider()
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(8, 10, 10, 10)).Children(func() {
			ui.Switch(st.autoSync, "Auto-sync")
			ui.Text(func() string {
				if st.autoSync.Get() {
					return "Checks mail every 60 seconds."
				}
				return "Automatic sync is paused."
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.35))
			ui.Text("Closing the window keeps it in the tray.").
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.LineHeight(1.35), s.Wrap(true))
		})
	})
}

func (st *uiState) toolbar(bar ui.Reader[ui.TitleBar]) {
	ui.Row().DragWindow().Style(s.Dynamic(func() s.Attr {
		b := bar.Get()
		return s.Of(
			s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
			s.Height(max(b.Height, 44)),
			s.Padding(4, b.Right+16, 4, 16),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
			s.Background(s.Palette.Background),
		)
	})).Children(func() {
		ui.Text(func() string {
			switch st.page.Get() {
			case "diagnostics":
				return "Diagnostics"
			case "logs":
				return "Bridge Log"
			default:
				return "Status"
			}
		}).Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
		ui.Spacer()
		ui.Show(func() bool { return st.page.Get() == "diagnostics" }, func() {
			btn := buttonWithIcon("Run Checks", iconRefresh, false, func() {
				st.startAction(uiCommand{kind: cmdRefresh}, "Running checks...")
			})
			btn.Key("run-doctor-btn").Disabled(func() bool { return st.busy.Get() })
		})
		ui.Show(func() bool { return st.page.Get() == "logs" }, func() {
			btn := buttonWithIcon("Refresh", iconRefresh, false, func() {
				st.logs.Set(st.logRows())
			})
			btn.Key("refresh-logs-btn")
		})
	})
}

func issueCount(checks []doctorCheck) int {
	n := 0
	for _, c := range checks {
		if c.level != checkOK {
			n++
		}
	}
	return n
}

func noticeBG(k noticeKind) tone {
	switch k {
	case noticeSuccess:
		return toneSuccess
	case noticeError:
		return toneDanger
	default:
		return toneAccent
	}
}

func (st *uiState) noticeBanner() {
	ui.Show(func() bool { return st.note.Get().text != "" }, func() {
		note := func() noticeView { return st.note.Get() }
		ui.Column().Style(s.Width(s.Fill), s.Padding(10, 16, 0, 16)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
				s.Padding(8, 10), s.Radius(8),
				s.BorderWidth(1),
				s.Background(s.Palette.Surface),
				s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Dynamic(func() {
					ic := iconInfo
					switch note().kind {
					case noticeSuccess:
						ic = iconCheckCircle
					case noticeError:
						ic = iconAlert
					}
					ui.Icon(ic).Style(s.Width(15), s.Height(15), s.NoShrink(true), s.TextColor(toneFG(noticeBG(note().kind))))
				})
				ui.Text(func() string { return note().text }).
					Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.Wrap(true), s.LineHeight(1.35))
				ui.Row().Role(ui.RoleButton).Label("Dismiss").Focusable().OnClick(st.clearNotice).
					Style(s.Width(22), s.Height(22), s.Radius(5), s.NoShrink(true), s.Cursor(s.CursorPointer),
						s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center),
						s.Hover(s.Background(s.Palette.SurfaceHover))).
					Children(func() {
						ui.Icon(iconX).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted))
					})
			})
		})
	})
}

func commandBox(cmd string) ui.Element {
	c := ui.Current()
	return ui.Row().Style(
		s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8),
		s.Padding(5, 8, 5, 10), s.Radius(6),
		s.Background(s.Palette.Background),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Icon(iconKey).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(cmd).Style(s.Font("monospace"), s.FontSize(12), s.Grow(1), s.SingleLine(true))
		ui.Button("Copy").Label("Copy command").Tooltip("Copy command").OnClick(func() {
			c.WriteClipboard(cmd)
			c.Toast("Copied to clipboard")
		}).Style(s.Padding(2, 8))
	})
}

func (st *uiState) statusPane() {
	ui.Column().Style(contentColStyle).Key("overview-pane").Children(func() {
		st.statusHero()
		st.connectionsCard()
		ui.Show(func() bool { return st.snap.Get().enrolled }, st.statsRow)
		ui.Show(func() bool { return !st.snap.Get().enrolled }, st.enrollCard)
		st.settingsCard()
		ui.Show(func() bool { return st.snap.Get().enrolled }, st.dangerCard)
	})
}

func (st *uiState) statusHero() {
	summary := func() statusSummary { return summarize(st.snap.Get()) }
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Dynamic(func() {
					sum := summary()
					ic := iconInfo
					switch sum.tone {
					case toneSuccess:
						ic = iconCheckCircle
					case toneWarning, toneDanger:
						ic = iconAlert
					case toneAccent:
						ic = iconShield
					}
					ui.Icon(ic).Style(s.Width(20), s.Height(20), s.NoShrink(true), s.TextColor(toneFG(sum.tone)))
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(func() string { return summary().title }).
						Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
					ui.Text(func() string { return summary().detail }).
						Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Wrap(true), s.LineHeight(1.35))
				})
				ui.Show(func() bool { return summary().ready },
					func() {
						btn := buttonWithIcon("Sync Now", iconRefresh, true, func() {
							st.startAction(uiCommand{kind: cmdSync}, "Syncing...")
						})
						btn.Key("sync-btn").Disabled(func() bool { return st.busy.Get() })
					},
					func() {
						btn := buttonWithIcon("Recheck", iconRefresh, false, func() {
							st.startAction(uiCommand{kind: cmdRefresh}, "Checking...")
						})
						btn.Key("recheck-btn").Disabled(func() bool { return st.busy.Get() })
					},
				)
			})
			ui.Show(func() bool { return summary().command != "" }, func() {
				commandBox(summary().command)
			})
			ui.Show(func() bool { return st.snap.Get().enrolled }, func() {
				ui.Divider()
				ui.Row().Style(rowBetweenStyle).Children(func() {
					ui.Row().Style(s.Direction(s.Horizontal), s.Gap(5), s.Align(s.Center)).Children(func() {
						ui.Icon(iconClock).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted))
						ui.Text(func() string {
							return "Last sweep: " + displayLastRun(st.snap.Get().lastRun)
						}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					ui.Text(func() string {
						if st.autoSync.Get() {
							return "Auto-sync is on"
						}
						return "Auto-sync is paused"
					}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				})
			})
		})
	})
}

func (st *uiState) connectionsCard() {
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			st.outlookRow()
			ui.Show(func() bool { return st.snap.Get().enrolled }, func() {
				ui.Divider()
				st.orbitRow()
			})
		})
	})
}

func (st *uiState) outlookRow() ui.Element {
	auth := func() authStatus { return st.snap.Get().outlookAuth }
	return ui.Row().Style(rowCenterStyle).Children(func() {
		ui.Icon(iconMail).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.Accent))
		ui.Column().Style(colGrowStyle).Children(func() {
			ui.Text("Outlook").Style(cardTitleStyle)
			ui.Text(func() string { return st.snap.Get().outlookDetail }).
				Style(subtitleStyle).Style(s.Wrap(true))
		})
		ui.Dynamic(func() {
			statusLabel(auth().label(), authTone(auth()))
		})
	})
}

func (st *uiState) orbitRow() ui.Element {
	return ui.Row().Style(rowCenterStyle).Children(func() {
		ui.Icon(iconServer).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.Accent))
		ui.Column().Style(colGrowStyle).Children(func() {
			ui.Text("Orbit").Style(cardTitleStyle)
			ui.Text(func() string {
				snap := st.snap.Get()
				return snap.address + " · " + snap.deviceID
			}).Style(subtitleStyle).Style(s.Wrap(true))
		})
		statusLabel("Enrolled", toneAccent)
	})
}

func (st *uiState) statsRow() {
	card(func() {
		ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Center)).
			Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
			st.statCell("Delivered", func() int { return st.snap.Get().delivered })
			st.statCell("Pending", func() int { return st.snap.Get().pending })
			st.statCell("Skipped", func() int { return st.snap.Get().skipped })
		})
	})
}

func (st *uiState) statCell(label string, value func() int) ui.Element {
	return ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		ui.Text(func() string { return fmt.Sprintf("%d", value()) }).
			Style(s.FontSize(18), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.FontFeatures("tnum"))
	})
}

func (st *uiState) enrollCard() {
	noteText := func() string {
		if n := st.note.Get(); n.kind == noticeError && n.text != "" {
			return n.text
		}
		return "Enrolling replaces any existing enrollment without revoking it."
	}
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Key("enroll-card").Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Text("Connect to Orbit").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
				ui.Text("Enter your Orbit server URL, workspace ID, and a session or API token. The device key is generated on this computer.").
					Style(subtitleStyle).Style(s.Wrap(true))
			})
			ui.Form(func() {
				ui.Field("Server URL", func() {
					ui.TextInput(st.fieldServer).Placeholder("https://orbit.example.com").Style(inputStyle)
				}).Description("Use https:// unless you are connecting to localhost.")
				ui.Field("Workspace ID", func() {
					ui.TextInput(st.fieldWorkspace).Placeholder("ws-...").Style(inputStyle)
				})
				ui.Field("Device Name", func() {
					ui.TextInput(st.fieldName).Placeholder("Work Laptop (optional)").Style(inputStyle)
				})
				ui.Field("Token", func() {
					ui.TextInput(st.fieldToken).Password(true).Placeholder("__Host-orbit_session or orb_...").Style(inputStyle)
				}).Description("Tokens starting with orb_ are API tokens; anything else is a session cookie.")
			})
			ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text(noteText).Style(hintStyle).Style(s.Grow(1), s.MinWidth(0), s.Wrap(true))
				btn := buttonWithIcon("Enroll Device", iconDownload, true, st.submitEnroll)
				btn.Key("enroll-btn").Disabled(func() bool { return st.busy.Get() })
			})
		})
	})
}

func (st *uiState) settingsCard() {
	installed := func() bool { return st.snap.Get().installed }
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text("Application").Style(sectionLabelStyle)
		card(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Key("management-card").Children(func() {
				ui.Row().Style(rowCenterStyle).Children(func() {
					ui.Icon(iconDownload).Style(rowIconStyle)
					ui.Column().Style(colGrowStyle).Children(func() {
						ui.Text("Background install").Style(cardTitleStyle)
						ui.Text(func() string {
							loc := installLocationText()
							if installed() {
								return "Installed at " + loc + " and starts automatically."
							}
							return "Install to " + loc + " and start automatically with your computer."
						}).Style(subtitleStyle).Style(s.Wrap(true))
					})
					ui.Show(installed,
						func() {
							ui.Button("Uninstall").Key("uninstall-btn").OnClick(func() {
								st.startAction(uiCommand{kind: cmdUninstall}, "Uninstalling...")
							})
						},
						func() {
							ui.Button("Install").Key("install-btn").OnClick(func() {
								st.startAction(uiCommand{kind: cmdInstall}, "Installing...")
							})
						},
					)
				})
				ui.Divider()
				ui.Row().Style(rowCenterStyle).Children(func() {
					ui.Icon(iconLogin).Style(rowIconStyle)
					ui.Column().Style(colGrowStyle).Children(func() {
						ui.Text("Start at login").Style(cardTitleStyle)
						ui.Text("Launch Torbit Bridge in the tray when you sign in.").Style(subtitleStyle).Style(s.Wrap(true))
					})
					ui.Switch(st.launchAtLogin, "").Label("Start at login")
					ui.Watch(func() bool { return st.launchAtLogin.Get() }, func(on, prev bool) {
						if on == prev {
							return
						}
						if err := mygo.App.SetOpenAtLogin(on); err != nil {
							st.setNotice("Login item error: "+err.Error(), noticeError)
							st.launchAtLogin.Set(!on)
							return
						}
						if on {
							st.setNotice("Start at login enabled", noticeInfo)
						} else {
							st.setNotice("Start at login disabled", noticeInfo)
						}
					})
				})
				ui.Divider()
				ui.Row().Style(rowCenterStyle).Children(func() {
					ui.Icon(iconRefresh).Style(rowIconStyle)
					ui.Column().Style(colGrowStyle).Children(func() {
						ui.Text("Software update (v" + Version + ")").Style(cardTitleStyle)
						ui.Text(func() string { return updateSubtitle(st.update.Get()) }).Style(subtitleStyle).Style(s.Wrap(true))
					})
					ui.Show(func() bool { return st.update.Get().kind == uiAvailable },
						func() {
							ui.PrimaryButton("Upgrade").Key("upgrade-btn").OnClick(func() {
								target := st.update.Get().version
								st.update.Set(updateView{kind: updateUpgrading, version: target})
								st.startAction(uiCommand{kind: cmdUpgradeNow}, "Downloading and verifying update...")
							})
						},
						func() {
							ui.Show(func() bool {
								k := st.update.Get().kind
								return k == updateChecking || k == updateUpgrading
							},
								func() {
									ui.Button(func() string {
										if st.update.Get().kind == updateUpgrading {
											return "Upgrading..."
										}
										return "Checking..."
									}).Key("check-updates-btn").Disabled(func() bool { return st.busy.Get() })
								},
								func() {
									ui.Button("Check for Updates").Key("check-updates-btn").OnClick(func() {
										st.startAction(uiCommand{kind: cmdCheckForUpdates}, "Checking for updates...")
									})
								},
							)
						},
					)
				})
			})
		})
	})
}

func (st *uiState) dangerCard() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text("Device").Style(sectionLabelStyle)
		card(func() {
			ui.Row().Style(rowCenterStyle).Children(func() {
				ui.Icon(iconUserX).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.Danger))
				ui.Column().Style(colGrowStyle).Children(func() {
					ui.Text("Unenroll this device").Style(cardTitleStyle)
					ui.Text("Remove the local device key and enrollment from this computer.").Style(subtitleStyle).Style(s.Wrap(true))
				})
				ui.Show(st.confirmUnenroll,
					func() {
						ui.Row().Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("Cancel").Key("unenroll-cancel").OnClick(func() { st.confirmUnenroll.Set(false) })
							ui.Button("Confirm").Key("unenroll-confirm").Style(s.Of(
								s.Background(s.Palette.Danger),
								s.TextColor(s.Palette.AccentText),
								s.BorderWidth(0),
								s.Hover(s.Background(s.Palette.Danger.Alpha(0.85))),
							)).OnClick(func() {
								st.confirmUnenroll.Set(false)
								st.startAction(uiCommand{kind: cmdUnenrollLocal}, "Removing local enrollment...")
							})
						})
					},
					func() {
						ui.Button("Unenroll").Key("unenroll-btn").Style(s.Of(
							s.TextColor(s.Palette.Danger),
							s.BorderColor(s.Palette.Danger.Alpha(0.4)),
							s.Hover(s.Background(s.Palette.Danger.Alpha(0.1))),
						)).OnClick(func() { st.confirmUnenroll.Set(true) })
					},
				)
			})
		})
	})
}

func updateSubtitle(u updateView) string {
	switch u.kind {
	case updateChecking:
		return "Checking GitHub releases..."
	case uiUpToDate:
		return "Up to date (v" + u.version + ")"
	case uiAvailable:
		return "Update available: v" + u.version
	case updateUpgrading:
		return "Downloading and verifying v" + u.version + "..."
	case updateUpgraded:
		return "Upgraded to v" + u.version + ". Restart to apply."
	case updateError:
		return u.detail
	}
	return "v" + Version + " · Check GitHub releases for a newer version"
}

func (st *uiState) diagnosticsPane() {
	ui.Column().Style(contentColStyle).Key("doctor-pane").Children(func() {
		ui.Row().Style(rowBetweenStyle).Children(func() {
			ui.Text("Health Checks").Style(sectionLabelStyle)
			ui.Show(func() bool { return len(st.checks.Get()) > 0 }, func() {
				ui.Row().Style(s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Center)).Children(func() {
					statusLabel(func() string { return fmt.Sprintf("%d OK", countChecks(st.checks.Get(), checkOK)) }(), toneSuccess)
					ui.Show(func() bool { return countChecks(st.checks.Get(), checkWarn) > 0 }, func() {
						statusLabel(fmt.Sprintf("%d warnings", countChecks(st.checks.Get(), checkWarn)), toneWarning)
					})
					ui.Show(func() bool { return countChecks(st.checks.Get(), checkFail) > 0 }, func() {
						statusLabel(fmt.Sprintf("%d failed", countChecks(st.checks.Get(), checkFail)), toneDanger)
					})
				})
			})
		})
		ui.Show(func() bool { return len(st.checks.Get()) == 0 }, func() {
			card(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Padding(12, 0)).Children(func() {
					ui.Text("No checks yet").Style(cardTitleStyle)
					ui.Text("Run checks to verify your bridge setup.").Style(subtitleStyle)
				})
			})
		})
		ui.Show(func() bool { return len(st.checks.Get()) > 0 }, func() {
			ui.Column().Style(panelStyle, s.Gap(1)).
				Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
				ui.For(st.checks, func(c doctorCheck) string { return c.name }, func(c doctorCheck) {
					st.checkRow(c)
				})
			})
		})
	})
}

func countChecks(checks []doctorCheck, level checkLevel) int {
	n := 0
	for _, c := range checks {
		if c.level == level {
			n++
		}
	}
	return n
}

func (st *uiState) checkRow(c doctorCheck) {
	t := checkTone(c.level)
	ic := iconCheckCircle
	if c.level != checkOK {
		ic = iconAlert
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(10), s.Align(s.Start),
		s.Padding(10, 12), s.Background(s.Palette.Surface),
	).Children(func() {
		ui.Icon(ic).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(toneFG(t)))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(rowBetweenStyle).Children(func() {
				ui.Text(c.name).Style(cardTitleStyle)
				statusLabel(levelTag(c.level), t)
			})
			ui.Text(c.detail).Style(subtitleStyle).Style(s.Wrap(true))
			if c.hint != "" {
				ui.Row().Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(6)).Children(func() {
					ui.Icon(iconInfo).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
					ui.Text(c.hint).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0), s.Wrap(true), s.LineHeight(1.35))
				})
			}
		})
	})
}

func levelTag(level checkLevel) string {
	switch level {
	case checkOK:
		return "OK"
	case checkWarn:
		return "Warning"
	default:
		return "Failed"
	}
}

func (st *uiState) logsPane() {
	ui.Column().Style(contentColStyle).Key("logs-pane").Children(func() {
		ui.Show(func() bool { return len(st.logs.Get()) == 0 }, func() {
			card(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Padding(12, 0)).Children(func() {
					ui.Text("No log entries yet").Style(cardTitleStyle)
					ui.Text("Activity from sweeps and enrollment will appear here.").Style(subtitleStyle)
				})
			})
		})
		ui.Show(func() bool { return len(st.logs.Get()) > 0 }, func() {
			ui.Column().Style(panelStyle, s.Gap(1)).
				Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
				ui.For(st.logs, func(r logRow) int { return r.index }, func(r logRow) {
					ts, msg := parseLogLine(r.text)
					ui.Row().Key(fmt.Sprintf("log-line-%d", r.index)).Style(logRowStyle).Children(func() {
						if ts != "" {
							ui.Text(ts).Style(
								s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted),
								s.Width(148), s.NoShrink(true), s.NoWrap(true),
							)
						}
						ui.Text(msg).Style(
							s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.Text),
							s.Grow(1), s.MinWidth(0), s.BreakAll(true), s.LineHeight(1.4),
						)
					})
				})
			})
		})
	})
}
