package tui

// Folders in the sidebar: a host's folder is its store Group, and the store keeps the folder
// order and each host's place in its folder (pkg/store/folders.go). This file is the card
// that moves a host between folders, names a folder, and asks before one is deleted, and the
// moves shift+k/j make on folders and on the hosts in them.

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/p-arndt/hop/pkg/store"
)

// folderMode is which question the folder card asks.
type folderMode int

const (
	// folderPick lists where the host can go: a folder, no folder, or a new one.
	folderPick folderMode = iota
	// folderName takes a name: a new folder's, or a folder's new one.
	folderName
	// folderDelete asks before a folder goes.
	folderDelete
)

// folderChoice is one line of the move list.
type folderChoice struct {
	label  string
	folder string
	// fresh is "New folder…", which asks for a name and moves the host into it.
	fresh bool
}

// folderUI captures what it acts on when it opens, so the list moving underneath cannot
// change the host or folder the card names.
type folderUI struct {
	open bool
	mode folderMode
	// alias is the host being moved: in the list, and in a name for a folder made for it.
	alias string
	// folder is the folder being renamed or deleted; "" while naming a new one.
	folder  string
	choices []folderChoice
	cursor  int
	buf     string
	// members is how many hosts the folder to delete holds, for the question.
	members int
}

func (m *model) closeFolderCard() { m.folderCard = folderUI{} }

// openMovePicker lists the folders for h, the cursor on the one it is in.
func (m *model) openMovePicker(h store.Host) {
	choices := make([]folderChoice, 0, len(m.folders)+2)
	at := 0
	for _, f := range m.folders {
		if f == h.Group {
			at = len(choices)
		}
		choices = append(choices, folderChoice{label: f, folder: f})
	}
	if h.Group == "" {
		at = len(choices)
	}
	choices = append(choices, folderChoice{label: "No folder"}, folderChoice{label: "New folder…", fresh: true})
	m.folderCard = folderUI{open: true, mode: folderPick, alias: h.Alias, choices: choices, cursor: at}
	m.clearStatus()
}

// openFolderNew asks for an empty folder's name.
func (m *model) openFolderNew() {
	m.folderCard = folderUI{open: true, mode: folderName}
	m.clearStatus()
}

// openFolderRename asks for folder's new name, starting from the old one.
func (m *model) openFolderRename(folder string) {
	m.folderCard = folderUI{open: true, mode: folderName, folder: folder, buf: folder}
	m.clearStatus()
}

// openFolderDelete asks before folder goes, saying how many hosts it holds.
func (m *model) openFolderDelete(folder string) {
	n := 0
	for _, h := range m.hosts {
		if h.Group == folder {
			n++
		}
	}
	m.folderCard = folderUI{open: true, mode: folderDelete, folder: folder, members: n}
	m.clearStatus()
}

// handleFolderKey swallows every key while the card is up.
func (m *model) handleFolderKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	c := &m.folderCard
	key := msg.String()
	switch c.mode {
	case folderPick:
		switch key {
		case "esc", "q":
			m.closeFolderCard()
		case "up", "k", "ctrl+p":
			c.cursor = clamp(c.cursor-1, 0, len(c.choices)-1)
		case "down", "j", "ctrl+n":
			c.cursor = clamp(c.cursor+1, 0, len(c.choices)-1)
		case "enter", "right", "l":
			ch := c.choices[c.cursor]
			if ch.fresh {
				c.mode, c.buf = folderName, ""
				return m, nil
			}
			alias := c.alias
			m.closeFolderCard()
			m.moveHostTo(alias, ch.folder)
		}

	case folderName:
		switch key {
		case "esc":
			m.closeFolderCard()
		case "enter":
			m.submitFolderName()
		case "backspace":
			if r := []rune(c.buf); len(r) > 0 {
				c.buf = string(r[:len(r)-1])
			}
		case "ctrl+u":
			c.buf = ""
		default:
			if msg.Text != "" {
				c.buf += msg.Text
			}
		}

	case folderDelete:
		switch key {
		case "y", "enter":
			folder := c.folder
			m.closeFolderCard()
			if err := m.st.DeleteFolder(folder); err != nil {
				m.setStatus(statusErr, "delete folder: %v", err)
				return m, nil
			}
			m.reloadHosts()
			m.setStatus(statusOK, "deleted folder %s", folder)
		case "n", "esc", "q":
			m.closeFolderCard()
		}
	}
	return m, nil
}

// submitFolderName creates, renames, or creates-and-moves-into; a refusal (a blank or taken
// name) leaves the card up so the name can be fixed.
func (m *model) submitFolderName() {
	c := m.folderCard
	name := strings.TrimSpace(stripControl(c.buf))
	if name == "" {
		m.setStatus(statusErr, "folder name can't be empty")
		return
	}
	existing, taken := m.folderNamed(name)
	switch {
	case c.folder != "":
		if taken && existing != c.folder {
			m.setStatus(statusErr, "folder %q already exists", existing)
			return
		}
		if err := m.st.RenameFolder(c.folder, name); err != nil {
			m.setStatus(statusErr, "rename folder: %v", err)
			return
		}
		m.closeFolderCard()
		m.reloadHostsAtFolder(name)
		m.setStatus(statusOK, "renamed folder %s to %s", c.folder, name)
	case c.alias != "":
		// A name that is already a folder is that folder: the host goes into it.
		if taken {
			name = existing
		}
		m.closeFolderCard()
		m.moveHostTo(c.alias, name)
	default:
		if taken {
			m.setStatus(statusErr, "folder %q already exists", existing)
			return
		}
		if err := m.st.AddFolder(name); err != nil {
			m.setStatus(statusErr, "new folder: %v", err)
			return
		}
		m.closeFolderCard()
		m.reloadHostsAtFolder(name)
		m.setStatus(statusOK, "added folder %s", name)
	}
}

// groupOrder is the hosts in folder ("" for none), pinned ones included, in the order set by hand.
func (m *model) groupOrder(folder string) []string {
	var in []store.Host
	for _, h := range m.hosts {
		if h.Group == folder {
			in = append(in, h)
		}
	}
	sort.SliceStable(in, func(a, b int) bool { return in[a].Order < in[b].Order })
	out := make([]string, len(in))
	for i, h := range in {
		out[i] = h.Alias
	}
	return out
}

// moveHostTo puts alias at the end of folder ("" for none); a name not yet a folder becomes one.
func (m *model) moveHostTo(alias, folder string) {
	h, ok := m.hostByAlias(alias)
	if !ok || m.st == nil {
		return
	}
	if h.Group == folder {
		return
	}
	order := append(slices.DeleteFunc(m.groupOrder(folder), func(a string) bool { return a == alias }), alias)
	if err := m.st.SetHostOrder(folder, order); err != nil {
		m.setStatus(statusErr, "move %s: %v", alias, err)
		return
	}
	m.reloadHostsSelecting(alias)
	if folder == "" {
		m.setStatus(statusOK, "moved %s out of its folder", alias)
		return
	}
	m.setStatus(statusOK, "moved %s to %s", alias, folder)
}

// moveSelected is shift+k/j: a folder among the folders, a pinned host among the pinned, any
// other host within its folder. Order set by hand can't be set while a filter hides some of it.
func (m *model) moveSelected(delta int) {
	if folder, ok := m.selectedFolder(); ok {
		if m.filterOn() {
			m.setStatus(statusWarn, "clear the filter to move a folder")
			return
		}
		m.moveFolder(folder, delta)
		return
	}
	h, ok := m.selectedHost()
	if !ok {
		return
	}
	if h.Pinned {
		m.movePin(delta)
		return
	}
	switch {
	case !m.manualOrder():
		m.setStatus(statusWarn, "%s is not pinned — p pins it, or set Host order to manual to arrange hosts by hand", h.Alias)
		return
	case m.filterOn():
		m.setStatus(statusWarn, "clear the filter to move a host")
		return
	}
	m.moveHost(h, delta)
}

// moveHost swaps h with the next unpinned host in its folder in direction delta; the pinned
// ones keep their places, since they are not drawn there.
func (m *model) moveHost(h store.Host, delta int) {
	order := m.groupOrder(h.Group)
	i := slices.Index(order, h.Alias)
	if i < 0 || m.st == nil {
		return
	}
	j := i
	for j += sign(delta); j >= 0 && j < len(order); j += sign(delta) {
		if o, ok := m.hostByAlias(order[j]); ok && !o.Pinned {
			break
		}
	}
	if j < 0 || j >= len(order) {
		return
	}
	order[i], order[j] = order[j], order[i]
	if err := m.st.SetHostOrder(h.Group, order); err != nil {
		m.setStatus(statusErr, "move %s: %v", h.Alias, err)
		return
	}
	m.reloadHostsSelecting(h.Alias)
	m.clearStatus()
}

// moveFolder swaps folder with its neighbour in direction delta.
func (m *model) moveFolder(folder string, delta int) {
	order := slices.Clone(m.folders)
	i := slices.Index(order, folder)
	j := i + sign(delta)
	if i < 0 || j < 0 || j >= len(order) || m.st == nil {
		return
	}
	order[i], order[j] = order[j], order[i]
	if err := m.st.SetFolderOrder(order); err != nil {
		m.setStatus(statusErr, "move folder: %v", err)
		return
	}
	m.reloadHostsAtFolder(folder)
	m.clearStatus()
}

// Card geometry.
const (
	folderMaxW   = 44
	folderFloorW = 20
)

func (m *model) folderInnerW() int {
	room := max(m.width-2*cardPadX-2, folderFloorW)
	return clamp(folderMaxW, folderFloorW, room)
}

// renderFolderCard draws the card; every line is truncated, since a wrapping modal spills
// past its border.
func (m *model) renderFolderCard() string {
	c := m.folderCard
	w := m.folderInnerW()
	var b strings.Builder

	switch c.mode {
	case folderPick:
		b.WriteString(truncate(titleStyle.Render("MOVE ")+accentText.Render(stripControl(c.alias)), w))
		b.WriteString("\n\n")
		for i, ch := range c.choices {
			bar, label := "  ", settingsLabel.Render(stripControl(ch.label))
			if i == c.cursor {
				bar, label = selBar+" ", settingsLabelSel.Render(stripControl(ch.label))
			}
			if h, ok := m.hostByAlias(c.alias); ok && !ch.fresh && ch.folder == h.Group {
				label += faint.Render("  here")
			}
			b.WriteString(truncate(bar+label, w))
			b.WriteString("\n")
		}
		b.WriteString("\n")
		b.WriteString(rule(w))
		b.WriteString("\n")
		b.WriteString(truncate(keyHint("enter", "move")+"  "+keyHint("esc", "cancel"), w))

	case folderName:
		title, verb := "NEW FOLDER", "add"
		switch {
		case c.folder != "":
			title, verb = "RENAME FOLDER", "rename"
		case c.alias != "":
			verb = "move " + stripControl(c.alias) + " in"
		}
		b.WriteString(truncate(titleStyle.Render(title), w))
		b.WriteString("\n\n")
		b.WriteString(truncate(settingsLabelSel.Render("Name"), w))
		b.WriteString("\n")
		b.WriteString(m.renderFolderInput(w))
		b.WriteString("\n\n")
		b.WriteString(rule(w))
		b.WriteString("\n")
		b.WriteString(truncate(keyHint("enter", verb)+"  "+keyHint("esc", "cancel")+"  "+keyHint("ctrl+u", "clear"), w))

	case folderDelete:
		b.WriteString(truncate(titleStyle.Render("DELETE FOLDER"), w))
		b.WriteString("\n\n")
		body := dimStyle.Render("Delete ") + accentText.Render(stripControl(c.folder)) + dimStyle.Render("?")
		b.WriteString(truncate(body, w))
		b.WriteString("\n")
		what := "It is empty."
		if c.members > 0 {
			what = fmt.Sprintf("Its %d %s move out of it; none is deleted.", c.members, plural(c.members, "host", "hosts"))
		}
		b.WriteString(wrapDim(what, w))
		b.WriteString("\n\n")
		b.WriteString(truncate(keyHint("y", "delete")+"  "+keyHint("n", "cancel"), w))
	}
	return cardBox.Width(w + 2*cardPadX).Render(b.String())
}

func (m *model) renderFolderInput(w int) string {
	const indent = "    "
	vw := w - len(indent)
	text := truncate(stripControl(m.folderCard.buf), vw-3) + accentText.Render("▏")
	return indent + inputStyle.Width(vw).Render(text)
}

// folderHints is the footer while the card is up.
func (m *model) folderHints() ([]string, []string) {
	switch m.folderCard.mode {
	case folderPick:
		return []string{keyHint("↑↓", "pick"), keyHint("enter", "move"), keyHint("esc", "cancel")}, nil
	case folderDelete:
		return []string{keyHint("y", "delete"), keyHint("n", "cancel")}, nil
	}
	return []string{keyHint("enter", "save"), keyHint("esc", "cancel"), keyHint("ctrl+u", "clear")}, nil
}
