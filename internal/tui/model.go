package tui

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/p-arndt/hop/internal/filebrowser"
	"github.com/p-arndt/hop/internal/keys"
	"github.com/p-arndt/hop/pkg/config"
	"github.com/p-arndt/hop/pkg/store"
)

// statusKind is carried alongside the text so a status's color is never sniffed back out of it.
type statusKind int

const (
	statusInfo statusKind = iota
	statusOK
	statusWarn
	statusErr
)

// paneMode says where the keystrokes go, and only that — not what is drawn.
type paneMode int

const (
	modeList paneMode = iota
	modeShell
	// modeScrollback is its own mode because a pane paused in its history forwards nothing to the far end.
	modeScrollback
	modeBrowser
	modeEditor
	// modeDrawer is the terminal panel under the files: a shell, but not a shell tab.
	modeDrawer
)

func (f *focus) focused() bool { return f.mode == modeShell || f.mode == modeScrollback }

func (f *focus) scrolling() bool { return f.mode == modeScrollback }

func (f *focus) browsing() bool { return f.mode == modeBrowser }

func (f *focus) editing() bool { return f.mode == modeEditor }

// inPane reports whether a tab holds the keyboard, i.e. the sidebar does not.
func (f *focus) inPane() bool { return f.mode != modeList }

// layout is embedded so m.width and m.paneW keep reading as before; only a resize or a column toggle writes it.
type layout struct {
	// frame is a cache: nothing writes it but recomputeLayout, and View re-derives it before measuring.
	frame frame
	// drawerPct is the terminal panel's share of the body, 0 for the default. Session-only.
	drawerPct int
	// treeHidden is session-only, never a persisted setting.
	treeHidden bool
	// sidebarHidden undocks the sidebar in a window that has room for it, so the content
	// takes the whole width and the sidebar floats while it has the keyboard. Session-only.
	sidebarHidden bool
	// shape is what the panes were last sized for; see syncView.
	shape  layoutShape
	width  int
	height int
	paneW  int
	paneH  int
	ready  bool
}

// focus is where the keyboard is and what the pointer is holding. Also embedded.
type focus struct {
	chords chordState
	// footerChords remembers which drawn hints are leader chords, and their parts, so the
	// footer can gather them behind one leader keycap. See legend.
	footerChords map[string]chordPart
	// sel stands in for the terminal's own selection, which never happens because hop reports the mouse.
	sel selection
	// resizingDrawer is a drag on the terminal panel's top edge, which moves the edge.
	resizingDrawer bool
	// sizingDrawer holds the keyboard on the panel's size after one resize key, so the next
	// steps need no leader.
	sizingDrawer bool
	// dragGen numbers the autoscroll chains a drag starts, so a tick armed for a stale edge is dropped.
	dragGen int
	// active is the alias of the host in front ("" means none: the content area shows the
	// recent places and the details of the host under the cursor).
	active string
	mode   paneMode
	// back is where the keyboard was before the sidebar took it, which esc returns it to;
	// backOK is false when it came from nowhere. See toSidebar.
	back   paneMode
	backOK bool
	// escGuard swallows an esc that is the second of a double esc whose first one already
	// left the sidebar, so esc esc there means what esc means rather than reaching the pane.
	escGuard time.Time
	// shown is the host in front; last is the one before it. See noteHost.
	shown string
	last  string
	// used stamps each target with when the keyboard was last in it, from useSeq; current is
	// the one it is in now. See noteTarget. usedAt is the same moment on the clock, for the
	// "4m ago" go to and the recent places show; the order is used's.
	used    map[target]int
	usedAt  map[target]time.Time
	useSeq  int
	current target
}

type model struct {
	layout
	focus

	st    *store.Store
	hosts []store.Host
	// folders is the store's folder order, empty folders included; each heads a section.
	folders []string

	// filtered holds indices into hosts; highlights holds, per hosts-index, the matched rune offsets.
	filtered   []int
	highlights map[int][]int

	// rows is the host list's draw order with headings interleaved; the cursor stays an index into filtered.
	rows []listRow

	cursor int
	// cursorTab is the tab row under its host the cursor stands on, zero on the host's own row.
	cursorTab target
	// cursorFolder is the folder whose heading the cursor stands on, "" on a host or tab row.
	cursorFolder string
	// fold is the user's word on which hosts show their tabs; see expanded.
	fold map[string]bool

	// recent is the recent places the content area offers with no host in front, rebuilt
	// with rows; recentAt is the one the cursor stands on, counted from 1, and 0 while it is
	// in the sidebar.
	recent   []target
	recentAt int

	// binds is the keys registry with the user's config applied; handlers and legends both resolve against it.
	binds keys.Map

	// reader holds whatever sequence is half-typed. One per model: two readers would each hold half a chord.
	reader keys.Reader

	filtering bool
	filter    string

	sessions map[string]*session

	connecting map[string]bool

	// pending holds, per alias, what a reconnect in flight has to put back. See reconnect.go.
	pending map[string]reconnectPlan

	// notify is signalled by live panes so the UI repaints event-driven rather than on a ticker.
	notify chan struct{}

	// pasteCoalesce is only true on Windows, which delivers a paste as synthesised keystrokes. See paste.go.
	paste         pasteBuf
	pasteCoalesce bool
	// clock is nil in a running hop; tests set it, since they cannot type at human speed.
	clock func() time.Time

	// clipOK mirrors cfg.Clipboard for the panes, whose output pump cannot read cfg off this goroutine.
	clipOK atomic.Bool
	// clipWrite is nil in a running hop; tests set it rather than write the real machine's clipboard.
	clipWrite func(string) error

	// keycast holds and draws nothing unless built with `-tags hopdemo`.
	keycast keycastState

	help bool
	// helpScroll is clamped by renderHelp, since only the drawing knows how long the body came out.
	helpScroll int

	// updateLatest is the newer release the startup check found, or "".
	updateLatest string

	nextEdID int
	nextShID int

	cfg config.Config
	// pointerHintShown keeps the shift+drag hint to once a run: it is advice, not a warning.
	pointerHintShown bool
	// mouseOn is what the terminal was last asked for, which is not cfg.Mouse until Init has run.
	mouseOn  bool
	settings settingsUI

	hostForm hostFormUI
	confirm  confirmUI

	// guidance is up only on an install that has never written a config file.
	guidance guidanceUI

	palette    paletteUI
	hostSwitch hostSwitchUI
	menu       menuUI
	folderCard folderUI

	importer importUI

	tunnels tunnelUI

	hostKey hostKeyUI

	// auth holds a dial open rather than replaying it, so it must always answer (see authprompt.go).
	auth      authUI
	prompts   chan authPromptMsg
	authQueue []authPromptMsg

	// statusGen identifies the message, so the timer retiring it cannot retire its successor.
	status     string
	statusKind statusKind
	statusGen  int

	// ticking says the spinner ticker is already running, so a second connect does not start a second one.
	spinFrame int
	ticking   bool

	// blinkGen numbers the blink chain, so the setting switched off and on again cannot leave two clocks.
	cursorUp bool
	blinking bool
	blinkGen int
}

// Run builds the model, loads hosts, and runs the Bubble Tea program.
func Run(st *store.Store) error {
	hosts, err := st.Hosts()
	if err != nil {
		return err
	}
	// Settings are advisory: an unreadable config yields defaults rather than an error.
	cfg := config.Load()
	setAccent(cfg.Accent)

	m := &model{
		st:            st,
		hosts:         hosts,
		folders:       st.Folders(),
		sessions:      make(map[string]*session),
		connecting:    make(map[string]bool),
		pending:       make(map[string]reconnectPlan),
		highlights:    make(map[int][]int),
		notify:        make(chan struct{}, 1),
		prompts:       make(chan authPromptMsg),
		cfg:           cfg,
		pasteCoalesce: coalescePastes(),
	}
	m.applyClipboard()
	m.applyFilter()
	// Guidance chains into the import card, so the two never stand on top of each other (see answerGuidance).
	switch {
	case !config.Exists():
		m.openGuidance()
	case len(hosts) == 0 && haveSSHConfig():
		m.openImport(true)
	}
	// Failing to update ~/.ssh/config costs only the ssh/scp integration, so it warns rather than refuses to start.
	if err := st.IncludeWarning(); err != nil {
		m.setStatus(statusWarn, "hosts saved, but ~/.ssh/config was not updated: %v", err)
	}
	m.applyKeybindings()
	// 120fps: the default 60 puts up to 16ms between a keystroke's echo arriving and the screen showing it.
	// The alt screen is a property of the view in v2; only the frame rate is an option.
	p := tea.NewProgram(m, tea.WithFPS(120))
	_, err = p.Run()
	return err
}

func (m *model) applyKeybindings() {
	binds, bindingErrors := keys.New(m.cfg.Keybindings)
	m.binds = binds
	if len(bindingErrors) > 0 {
		messages := make([]string, len(bindingErrors))
		for i, err := range bindingErrors {
			messages[i] = err.Error()
		}
		m.setStatus(statusWarn, "%s", strings.Join(messages, "; "))
	}
}

func (m *model) Init() tea.Cmd {
	// The mouse is view state in v2, so View is the only path deciding it.
	return tea.Batch(waitForOutput(m.notify), waitAuthPrompt(m.prompts), updateCheckCmd(), m.applyCursorBlink())
}

// Update dispatches the message, then arms the expiry timer for any status line it put up.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	gen := m.statusGen
	next, cmd := m.update(msg)
	m.noteHost()
	m.syncView()
	// After syncView, which can still move the keyboard off a panel that went.
	m.noteTarget()
	// The sidebar is always on screen, and what is open on every host is in it.
	m.buildRows()
	if m.ready && m.layoutShape() != m.shape {
		// The rows decide how tall the hosts box is, and so the tree box under it.
		m.relayout()
	}
	if p := m.previewCmd(); p != nil {
		cmd = tea.Batch(cmd, p)
	}
	if m.statusGen != gen && m.status != "" {
		cmd = tea.Batch(cmd, expireStatusCmd(m.statusGen))
	}
	return next, cmd
}

// previewCmd loads the files tab's preview when the entry under the tree's cursor changed.
func (m *model) previewCmd() tea.Cmd {
	if !m.previewOn() {
		return nil
	}
	return m.sessions[m.active].browser.PreviewCmd()
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		m.relayout()
		return m, nil

	case redrawMsg:
		// Re-arm the single output subscriber; View() runs right after this returns.
		return m, waitForOutput(m.notify)

	case tickMsg:
		m.spinFrame++
		if len(m.connecting) == 0 {
			m.ticking = false
			return m, nil
		}
		return m, tickCmd()

	case updateAvailableMsg:
		m.updateLatest = msg.latest
		return m, nil

	case dragScrollMsg:
		return m, m.dragScrollTick(msg.gen)

	case cursorBlinkMsg:
		return m, m.cursorBlinkTick(msg.gen)

	case statusExpiredMsg:
		// Only if it is still the message this timer was armed for.
		if msg.gen == m.statusGen {
			m.status = ""
		}
		return m, nil

	case authPromptMsg:
		// Re-arm the subscriber first: a second host's dial must not be left with nobody listening.
		m.openAuthPrompt(msg)
		return m, waitAuthPrompt(m.prompts)

	case connectedMsg:
		return m.shellLanded(msg)

	case shellExitedMsg:
		return m.shellExited(msg)

	case drawerLandedMsg:
		return m.drawerLanded(msg)

	case sessionLostMsg:
		return m.sessionLost(msg)

	case tunnelsStartedMsg:
		return m.tunnelsLanded(msg)

	case tunnelStoppedMsg:
		return m.tunnelStopped(msg)

	case browserOpenedMsg:
		return m.browserLanded(msg)

	case filebrowser.Msg:
		s := m.sessions[msg.Alias]
		if s == nil || s.browser == nil {
			return m, nil
		}
		if open, ok := msg.Body.(filebrowser.OpenFileMsg); ok {
			return m, m.openFile(msg.Alias, open)
		}
		return m, s.browser.Update(msg)

	case editorOpenedMsg:
		return m.editorLanded(msg)

	case editorExitedMsg:
		return m.editorExited(msg)

	case pasteFlushMsg:
		// Only if nothing was typed since this flush was armed: a key in between armed one of its own.
		if msg.seq == m.paste.seq {
			m.flushPaste()
		}
		return m, nil

	// Presses only: tea.KeyMsg is an interface in v2 and a release satisfies it too.
	case tea.KeyPressMsg:
		m.keycastRecord(msg.String())
		return m.handleKey(msg)

	// A terminal that brackets its pastes says so; the Windows console does not, which is
	// what the burst detection in paste.go is for.
	case tea.PasteMsg:
		m.flushPaste()
		return m.handlePaste(msg.Content)

	case tea.MouseMsg:
		// The pointer moving ends the burst: whatever it does next must land after the keys that preceded it.
		m.flushPaste()
		return m.handleMouse(toMouseEvt(msg))
	}

	return m, nil
}

// ---- status ----

// setStatus stamps a fresh generation and strips control characters, since statuses embed remote-derived strings.
func (m *model) setStatus(kind statusKind, format string, args ...any) {
	m.status = stripControl(fmt.Sprintf(format, args...))
	m.statusKind = kind
	m.statusGen++
}

// reportInput warns on a refused write: dropped keystrokes must never be silent. See terminal.Pane.send.
func (m *model) reportInput(sent bool) {
	if sent {
		return
	}
	m.setStatus(statusWarn, "%s is not reading input: keystrokes dropped", m.active)
}

// clearStatus bumps the generation too, so a timer in flight cannot fire against whatever comes next.
func (m *model) clearStatus() {
	m.status = ""
	m.statusKind = statusInfo
	m.statusGen++
}

// withSpinner starts the spinner clock alongside cmd, unless it is already running.
func (m *model) withSpinner(cmd tea.Cmd) tea.Cmd {
	if m.ticking {
		return cmd
	}
	m.ticking = true
	return tea.Batch(cmd, tickCmd())
}
