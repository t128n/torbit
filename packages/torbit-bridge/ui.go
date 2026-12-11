package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// uiSnapshot is what the Status tab shows. It is comparable so that a signal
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
	note            *ui.Signal[string]
	update          *ui.Signal[updateView]
	tab             *ui.Signal[int]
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
	autoFlag  atomic.Bool
	test      bool

	window *mygo.Window
	tray   *mygo.Tray
}

func newUIState() *uiState {
	st := &uiState{
		snap:            ui.NewSignal(uiSnapshot{}),
		checks:          ui.NewSignalFunc([]doctorCheck{}, equalChecks),
		logs:            ui.NewSignalFunc([]logRow{}, equalLogs),
		note:            ui.NewSignal(""),
		update:          ui.NewSignal(updateView{kind: updateIdle}),
		tab:             ui.NewSignal(0),
		autoSync:        ui.NewSignal(true),
		launchAtLogin:   ui.NewSignal(false),
		confirmUnenroll: ui.NewSignal(false),
		fieldServer:     ui.NewSignal(""),
		fieldWorkspace:  ui.NewSignal(""),
		fieldToken:      ui.NewSignal(""),
		fieldName:       ui.NewSignal(""),
		cmds:            make(chan uiCommand, 8),
	}
	st.autoFlag.Store(true)
	return st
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

func (st *uiState) worker() {
	h, err := newHTTPClient()
	if err != nil {
		st.post(func() { st.note.Set("HTTP client error: " + err.Error()) })
		return
	}
	st.refresh(h)
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case cmd := <-st.cmds:
			st.runCommand(h, cmd)
		case <-ticker.C:
			if st.autoFlag.Load() {
				if msg, ok := st.syncNow(h); ok {
					st.setSnapshot(h, msg)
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
		st.setSnapshot(h, msg)
	case cmdEnroll:
		keys, err := openFileKeyStore()
		if err != nil {
			st.post(func() { st.note.Set(err.Error()) })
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
		msg := ""
		if err != nil {
			msg = err.Error()
		} else {
			msg = "Enrolled " + cfg.DeviceID
		}
		st.setSnapshot(h, msg)
	case cmdUnenrollLocal:
		keys, err := openFileKeyStore()
		if err != nil {
			st.post(func() { st.note.Set(err.Error()) })
			return
		}
		msg := "Local enrollment removed"
		if err := revoke(h, keys, nil, true); err != nil {
			msg = err.Error()
		}
		st.setSnapshot(h, msg)
	case cmdInstall:
		msg := ""
		if dest, err := installSelf(); err != nil {
			msg = err.Error()
		} else {
			msg = "Installed to " + dest
		}
		st.setSnapshot(h, msg)
	case cmdUninstall:
		msg := "Uninstalled auto-start and binary"
		if err := uninstallSelf(); err != nil {
			msg = err.Error()
		}
		st.setSnapshot(h, msg)
	case cmdCheckForUpdates:
		st.checkUpdates(h)
	case cmdUpgradeNow:
		st.upgradeNow(h)
	}
}

func (st *uiState) snapshotWith(h *httpClient, msg string) uiSnapshot {
	snap := localFastSnapshot()
	health := readMCPHealth()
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
	checks := diagnose(h)
	rows := st.logRows()
	st.post(func() {
		st.snap.Set(snap)
		st.checks.Set(checks)
		st.logs.Set(rows)
		st.note.Set(msg)
	})
	return snap
}

func (st *uiState) refresh(h *httpClient) {
	st.snapshotWith(h, "")
}

func (st *uiState) setSnapshot(h *httpClient, msg string) {
	st.snapshotWith(h, msg)
}

func (st *uiState) syncNow(h *httpClient) (string, bool) {
	cfg, err := readConfig()
	if err != nil || cfg == nil {
		st.post(func() { st.note.Set("Not enrolled") })
		return "", false
	}
	keys, err := openFileKeyStore()
	if err != nil {
		st.post(func() { st.note.Set(err.Error()) })
		return "", false
	}
	signer, err := keys.open(cfg.KeyName)
	if err != nil {
		st.post(func() { st.note.Set(err.Error()) })
		return "", false
	}
	adapter, mcpErr := connectMCP(120 * time.Second)
	if mcpErr != nil {
		st.post(func() { st.note.Set(mcpErr.message) })
		return "", false
	}
	eng := newEngine(h, cfg, signer, adapter)
	res, sweepErr := eng.runOnce()
	eng.close()
	if sweepErr != nil {
		st.post(func() { st.note.Set(sweepErr.Error()) })
		return "", false
	}
	msg := fmt.Sprintf("Delivered %d, pending %d", res.delivered, res.pending)
	return msg, true
}

func (st *uiState) checkUpdates(h *httpClient) {
	st.post(func() { st.update.Set(updateView{kind: updateChecking}); st.note.Set("Checking for updates...") })
	out, err := checkForUpdates(h, nil, nil)
	if err != nil {
		st.post(func() { st.update.Set(updateView{kind: updateError, detail: err.Error()}); st.note.Set(err.Error()) })
		return
	}
	switch out.kind {
	case checkUpToDate:
		msg := "Up to date (v" + out.current + ")"
		st.post(func() { st.update.Set(updateView{kind: uiUpToDate, version: out.current}); st.note.Set(msg) })
	case checkAvailable:
		msg := "Update available: v" + out.release.version
		st.post(func() {
			st.update.Set(updateView{kind: uiAvailable, version: out.release.version, detail: out.release.tagName})
			st.note.Set(msg)
		})
	case checkOlderTarget:
		msg := "Up to date (v" + out.current + ")"
		st.post(func() { st.update.Set(updateView{kind: uiUpToDate, version: out.current}); st.note.Set(msg) })
	}
}

func (st *uiState) upgradeNow(h *httpClient) {
	out, err := runUpgrade(h, upgradeOptions{})
	if err != nil {
		st.post(func() { st.update.Set(updateView{kind: updateError, detail: err.Error()}); st.note.Set(err.Error()) })
		return
	}
	switch out.kind {
	case upgradeUpgraded:
		msg := "Upgraded to v" + out.to + "; restart Torbit Bridge to apply"
		st.post(func() { st.update.Set(updateView{kind: updateUpgraded, version: out.to}); st.note.Set(msg) })
	case upgradeAlreadyOnVersion:
		msg := "Already on v" + out.version
		st.post(func() { st.update.Set(updateView{kind: uiUpToDate, version: out.version}); st.note.Set(msg) })
	}
}

func (st *uiState) submitEnroll() {
	server := strings.TrimSpace(st.fieldServer.Peek())
	workspace := strings.TrimSpace(st.fieldWorkspace.Peek())
	token := strings.TrimSpace(st.fieldToken.Peek())
	name := strings.TrimSpace(st.fieldName.Peek())
	if server == "" || workspace == "" || token == "" {
		st.note.Set("Server URL, Workspace ID, and Token are required")
		return
	}
	st.note.Set("Enrolling device...")
	st.sendCommand(uiCommand{kind: cmdEnroll, server: server, workspace: workspace, token: token, name: name})
}

func (st *uiState) sendCommand(cmd uiCommand) {
	select {
	case st.cmds <- cmd:
	default:
		st.note.Set("Busy; try again in a moment")
	}
}

func (st *uiState) showWindow() {
	if st.window == nil {
		return
	}
	st.window.Show()
	st.window.Focus()
}

func runUI() {
	mygo.App.SetName("Torbit Mail Bridge")
	st := newUIState()
	quitting := atomic.Bool{}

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
		st.window = mygo.NewWindow(mygo.WindowOptions{
			Title:  "Torbit Mail Bridge",
			Width:  560,
			Height: 620,
			Content: ui.View(func() {
				st.start()
				st.view()
			}),
		})
		st.window.OnClose(func(e *mygo.CloseEvent) {
			if quitting.Load() {
				return
			}
			e.PreventDefault()
			st.window.Hide()
		})

		menu := mygo.NewMenu([]*mygo.MenuItem{
			{ID: "show", Label: "Show Torbit Bridge", Click: func(*mygo.MenuItem, *mygo.Window) { st.showWindow() }},
			{ID: "sync", Label: "Sync Now", Click: func(*mygo.MenuItem, *mygo.Window) {
				st.note.Set("Syncing...")
				st.sendCommand(uiCommand{kind: cmdSync})
			}},
			mygo.Separator(),
			{ID: "quit", Label: "Quit", Click: func(*mygo.MenuItem, *mygo.Window) {
				quitting.Store(true)
				mygo.App.Quit()
			}},
		})
		icon, err := trayIconPNG()
		if err == nil {
			st.tray, _ = mygo.NewTray(mygo.TrayOptions{
				ID:             "dev.torbit.bridge",
				Icon:           icon,
				IconIsTemplate: true,
				ToolTip:        "Torbit Mail Bridge",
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

var (
	pageStyle = s.Of(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Palette.Background),
	)
	headerStyle = s.Of(
		s.Width(s.Fill), s.Height(40),
		s.Padding(16, 0), s.Gap(12),
		s.Align(s.Center), s.Justify(s.SpaceBetween),
	)
	bodyStyle = s.Of(s.Width(s.Fill), s.Grow(1), s.Padding(16), s.Gap(12))
	cardStyle = s.Of(
		s.Width(s.Fill), s.Padding(12), s.Gap(10),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	rowBetween = s.Of(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Justify(s.SpaceBetween))
	colGrow    = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))
	title      = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	subtitle   = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	small      = s.Of(s.FontSize(12), s.Gap(2))
	hintStyle  = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
)

func card(fn func()) ui.Element {
	return ui.Column().Style(cardStyle).Children(fn)
}

func badge(text string, level checkLevel) ui.Element {
	bg := s.Palette.SurfacePressed
	fg := s.Palette.Text
	switch level {
	case checkOK:
		bg, fg = s.Palette.Accent, s.Palette.AccentText
	case checkFail:
		bg, fg = s.Palette.Danger, s.Palette.InverseText
	}
	return ui.Badge(text).Style(s.Padding(6, 2), s.Background(bg), s.TextColor(fg))
}

func field(label, placeholder string, value *ui.Signal[string]) ui.Element {
	return ui.Column().Style(s.Gap(4)).Children(func() {
		ui.Text(label).Style(subtitle)
		ui.TextInput(value).Placeholder(placeholder).Style(s.Width(s.Fill), s.Padding(6))
	})
}

func (st *uiState) view() {
	st.start()

	ui.Column().Style(pageStyle).Children(func() {
		ui.Row().Style(headerStyle).Children(func() {
			ui.Text("Torbit Bridge").Style(title)
			ui.Switch(st.autoSync, "Auto-sync").Key("switch")
		})
		ui.Divider()
		ui.Column().Style(bodyStyle).Children(func() {
			ui.Segmented(st.tab, "Status", "Diagnostics", "Logs")
			ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					ui.Show(func() bool { return st.tab.Get() == 0 }, st.statusPane, st.diagnosticsOrLogs)
				})
			})
		})
	})
}

func (st *uiState) diagnosticsOrLogs() {
	ui.Show(func() bool { return st.tab.Get() == 1 }, st.diagnosticsPane)
	ui.Show(func() bool { return st.tab.Get() == 2 }, st.logsPane)
}

func (st *uiState) outlookRow() ui.Element {
	auth := func() authStatus { return st.snap.Get().outlookAuth }
	background := func() s.Color {
		switch auth() {
		case authAuthenticated:
			return s.Palette.Accent
		case authNeedsRefresh:
			return s.Palette.SurfacePressed
		default:
			return s.Palette.Danger
		}
	}
	foreground := func() s.Color {
		if auth() == authAuthenticated {
			return s.Palette.AccentText
		}
		if auth() == authNeedsRefresh {
			return s.Palette.Text
		}
		return s.Palette.InverseText
	}
	return ui.Row().Style(rowBetween).Children(func() {
		ui.Column().Style(colGrow).Children(func() {
			ui.Text("Outlook").Style(title)
			ui.Text(func() string { return st.snap.Get().outlookDetail }).Style(subtitle).Style(s.Wrap(true))
		})
		ui.Badge(func() string { return auth().label() }).
			Style(s.Padding(6, 2), s.Background(background), s.TextColor(foreground))
	})
}

func (st *uiState) statusPane() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Key("overview-pane").Children(func() {
		ui.Show(func() bool { return !st.snap.Get().enrolled },
			func() {
				card(func() { st.outlookRow() })
				st.enrollCard()
				st.installCard()
			},
			func() {
				card(func() {
					st.outlookRow()
					ui.Divider()
					ui.Row().Style(rowBetween).Children(func() {
						ui.Column().Style(colGrow).Children(func() {
							ui.Text("Orbit").Style(title)
							ui.Text(func() string {
								snap := st.snap.Get()
								return snap.address + " (" + snap.deviceID + ")"
							}).Style(subtitle).Style(s.Wrap(true))
						})
						badge("Enrolled", checkOK)
					})
					ui.Divider()
					ui.Row().Style(rowBetween).Children(func() {
						ui.Text(func() string { return st.hintText() }).Style(hintStyle).Style(s.Wrap(true), s.Grow(1), s.MinWidth(0))
						ui.Show(func() bool { return st.snap.Get().ready() },
							func() {
								ui.PrimaryButton("Sync Now").Key("sync-btn").OnClick(func() {
									st.note.Set("Syncing...")
									st.sendCommand(uiCommand{kind: cmdSync})
								})
							},
							func() {
								ui.PrimaryButton("Recheck").Key("recheck-btn").OnClick(func() {
									st.note.Set("Checking...")
									st.sendCommand(uiCommand{kind: cmdRefresh})
								})
							},
						)
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					st.statTile("Delivered", func() int { return st.snap.Get().delivered })
					st.statTile("Pending", func() int { return st.snap.Get().pending })
					st.statTile("Skipped", func() int { return st.snap.Get().skipped })
				})
				st.installCard()
			},
		)
	})
}

func (st *uiState) hintText() string {
	if note := st.note.Get(); note != "" {
		return note
	}
	snap := st.snap.Get()
	if !snap.mcpAvailable {
		return "Install msoutlook-mcp >= 0.3.0 and run `msoutlook login`"
	}
	if snap.outlookAuth != authAuthenticated {
		return "Run `msoutlook login` to sign in"
	}
	return "Last sweep: " + snap.lastRun
}

func (st *uiState) statTile(label string, value func() int) ui.Element {
	return ui.Column().Style(cardStyle, s.Grow(1)).Children(func() {
		ui.Text(label).Style(subtitle)
		ui.Text(func() string { return fmt.Sprintf("%d", value()) }).Style(title)
	})
}

func (st *uiState) enrollCard() {
	note := func() string {
		if n := st.note.Get(); n != "" {
			return n
		}
		return "Enter your Orbit server URL, workspace ID, and session or API token."
	}
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Key("enroll-card").Children(func() {
			ui.Text("Connect to Orbit").Style(title)
			field("Orbit Server URL", "https://orbit.example.com", st.fieldServer)
			ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					field("Workspace ID", "ws-...", st.fieldWorkspace)
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
					field("Device Name (optional)", "Work Laptop", st.fieldName)
				})
			})
			ui.Column().Children(func() {
				ui.Text("Session Cookie or API Token").Style(subtitle)
				ui.TextInput(st.fieldToken).Password(true).Placeholder("__Host-orbit_session or orb_...").Style(s.Width(s.Fill), s.Padding(6))
			})
			ui.Row().Style(rowBetween).Children(func() {
				ui.Text(note).Style(hintStyle).Style(s.Grow(1), s.MinWidth(0), s.Wrap(true))
				ui.PrimaryButton("Enroll Device").Key("enroll-btn").OnClick(st.submitEnroll)
			})
		})
	})
}

func (st *uiState) installCard() {
	installed := func() bool { return st.snap.Get().installed }
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Key("management-card").Children(func() {
			ui.Row().Style(rowBetween).Children(func() {
				ui.Column().Style(colGrow).Children(func() {
					ui.Text("Background install").Style(title)
					ui.Text(func() string {
						if installed() {
							return "Installed in ~/.local/share/bin (starts automatically)"
						}
						return "Install to ~/.local/share/bin and register auto-start"
					}).Style(subtitle).Style(s.Wrap(true))
				})
				ui.Show(installed,
					func() {
						ui.Button("Uninstall").Key("uninstall-btn").OnClick(func() {
							st.note.Set("Uninstalling...")
							st.sendCommand(uiCommand{kind: cmdUninstall})
						})
					},
					func() {
						ui.Button("Install").Key("install-btn").OnClick(func() {
							st.note.Set("Installing to ~/.local/share/bin...")
							st.sendCommand(uiCommand{kind: cmdInstall})
						})
					},
				)
			})
			ui.Divider()
			ui.Row().Style(rowBetween).Children(func() {
				ui.Column().Style(colGrow).Children(func() {
					ui.Text("Start at login").Style(title)
					ui.Text("Launch background menu bar app at sign-in").Style(subtitle).Style(s.Wrap(true))
				})
				ui.Switch(st.launchAtLogin, "Start at login")
				ui.Watch(func() bool { return st.launchAtLogin.Get() }, func(on, prev bool) {
					if on == prev {
						return
					}
					if err := mygo.App.SetOpenAtLogin(on); err != nil {
						st.note.Set("Login item error: " + err.Error())
						st.launchAtLogin.Set(!on)
						return
					}
					if on {
						st.note.Set("Start at login enabled")
					} else {
						st.note.Set("Start at login disabled")
					}
				})
			})
			ui.Divider()
			ui.Row().Style(rowBetween).Children(func() {
				ui.Column().Style(colGrow).Children(func() {
					ui.Text("Software update (v" + Version + ")").Style(title)
					ui.Text(func() string { return updateSubtitle(st.update.Get()) }).Style(subtitle).Style(s.Wrap(true))
				})
				ui.Show(func() bool { return st.update.Get().kind == uiAvailable },
					func() {
						ui.PrimaryButton("Upgrade").Key("upgrade-btn").OnClick(func() {
							target := st.update.Get().version
							st.update.Set(updateView{kind: updateUpgrading, version: target})
							st.note.Set("Downloading and verifying update...")
							st.sendCommand(uiCommand{kind: cmdUpgradeNow})
						})
					},
					func() {
						ui.Show(func() bool { return st.update.Get().kind == updateChecking || st.update.Get().kind == updateUpgrading },
							func() {
								ui.Button(func() string {
									if st.update.Get().kind == updateUpgrading {
										return "Upgrading..."
									}
									return "Checking..."
								}).Key("check-updates-btn")
							},
							func() {
								ui.Button("Check for Updates").Key("check-updates-btn").OnClick(func() {
									st.sendCommand(uiCommand{kind: cmdCheckForUpdates})
								})
							},
						)
					},
				)
			})
			ui.Show(func() bool { return st.snap.Get().enrolled },
				func() {
					ui.Divider()
					ui.Row().Style(rowBetween).Children(func() {
						ui.Text("Remove local device key & enrollment").Style(hintStyle).Style(s.Grow(1), s.MinWidth(0))
						ui.Show(st.confirmUnenroll,
							func() {
								ui.Row().Style(s.Gap(6)).Children(func() {
									ui.Button("Cancel").Key("unenroll-cancel").OnClick(func() { st.confirmUnenroll.Set(false) })
									ui.Button("Confirm").Key("unenroll-confirm").OnClick(func() {
										st.confirmUnenroll.Set(false)
										st.note.Set("Removing local enrollment...")
										st.sendCommand(uiCommand{kind: cmdUnenrollLocal})
									}).Style(s.Background(s.Palette.Danger), s.TextColor(s.Palette.InverseText))
								})
							},
							func() {
								ui.Button("Unenroll").Key("unenroll-btn").OnClick(func() { st.confirmUnenroll.Set(true) })
							},
						)
					})
				},
			)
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
	return "Check GitHub releases for a newer version"
}

func (st *uiState) diagnosticsPane() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Key("doctor-pane").Children(func() {
		ui.Row().Style(rowBetween).Children(func() {
			ui.Text("Health Checks").Style(subtitle)
			ui.Button("Run Checks").Key("run-doctor-btn").OnClick(func() {
				st.note.Set("Checking...")
				st.sendCommand(uiCommand{kind: cmdRefresh})
			})
		})
		ui.For(st.checks, func(c doctorCheck) string { return c.name }, func(c doctorCheck) {
			card(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Row().Style(rowBetween).Children(func() {
						ui.Text(c.name).Style(title)
						badge(levelTag(c.level), c.level)
					})
					ui.Text(c.detail).Style(subtitle).Style(s.Wrap(true))
					if c.hint != "" {
						ui.Text(c.hint).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Accent))).Style(s.Wrap(true))
					}
				})
			})
		})
		ui.Show(func() bool { return len(st.checks.Get()) == 0 }, func() {
			ui.Text("No checks yet; run them to see health.").Style(subtitle)
		})
	})
}

func levelTag(level checkLevel) string {
	switch level {
	case checkOK:
		return "OK"
	case checkWarn:
		return "WARN"
	default:
		return "FAIL"
	}
}

func (st *uiState) logsPane() {
	card(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Key("logs-pane").Children(func() {
			ui.Row().Style(rowBetween).Children(func() {
				ui.Text("Bridge Log").Style(subtitle)
				ui.Button("Refresh").Key("refresh-logs-btn").OnClick(func() {
					st.logs.Set(st.logRows())
				})
			})
			ui.Divider()
			ui.Show(func() bool { return len(st.logs.Get()) == 0 }, func() {
				ui.Text("No log entries yet.").Style(subtitle)
			})
			ui.For(st.logs, func(r logRow) int { return r.index }, func(r logRow) {
				ui.Text(r.text).Key(fmt.Sprintf("log-line-%d", r.index)).Style(s.Of(s.FontSize(11), s.TextColor(s.Palette.Text))).Style(s.Wrap(true))
			})
		})
	})
}
