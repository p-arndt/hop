package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/p-arndt/hop/internal/keys"
	"github.com/p-arndt/hop/pkg/config"
	"github.com/p-arndt/hop/pkg/store"
)

// folderModel has hosts a and b in folder prod, c in none, and an empty folder lab after prod.
func folderModel(t *testing.T) *model {
	t.Helper()
	m := hostMgmtModel(t,
		store.Host{Alias: "a", HostName: "a.test", Group: "prod", Visits: 30},
		store.Host{Alias: "b", HostName: "b.test", Group: "prod", Visits: 20},
		store.Host{Alias: "c", HostName: "c.test", Visits: 10},
	)
	if err := m.st.AddFolder("lab"); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	return m
}

func joined(s []string) string { return strings.Join(s, ",") }

func wantRows(t *testing.T, m *model, want ...string) {
	t.Helper()
	if got := rowKinds(m); joined(got) != joined(want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

func groupOf(t *testing.T, m *model, alias string) string {
	t.Helper()
	h, ok := m.hostByAlias(alias)
	if !ok {
		t.Fatalf("no host %q", alias)
	}
	return h.Group
}

// Every folder heads a section in the store's order, empty ones too; the hosts in none come last.
func TestFoldersAreSections(t *testing.T) {
	m := folderModel(t)
	wantRows(t, m, "#prod", "a", "b", "#lab", "#HOSTS", "c")

	// A pinned host shows under PINNED alone.
	if err := m.st.SetPinned("b", true); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	wantRows(t, m, "#PINNED", "b", "#prod", "a", "#lab", "#HOSTS", "c")
}

// The cursor stops on a folder's heading, and there no host is selected.
func TestCursorStopsOnFolderHeadings(t *testing.T) {
	m := folderModel(t)
	m.cursor = 1 // b
	m.handleKey(key(t, "down"))
	if f, ok := m.selectedFolder(); !ok || f != "lab" {
		t.Fatalf("after ↓ from b: folder %q %v, want lab", f, ok)
	}
	if _, ok := m.selectedHost(); ok {
		t.Fatal("a host is selected on a folder heading")
	}
	m.handleKey(key(t, "down"))
	if h, ok := m.selectedHost(); !ok || h.Alias != "c" {
		t.Fatalf("after ↓ from lab: %q, want c", h.Alias)
	}
	m.handleKey(key(t, "up"))
	if f, _ := m.selectedFolder(); f != "lab" {
		t.Fatalf("after ↑ from c: folder %q, want lab", f)
	}
	if !strings.Contains(m.renderList(40, 12), "LAB") {
		t.Fatal("the folder heading is not drawn in capitals")
	}
}

// m lists the folders; picking one moves the host to its end.
func TestMoveKeyMovesHostToFolder(t *testing.T) {
	m := folderModel(t)
	m.cursor = 2 // c, in no folder
	m.handleKey(key(t, "m"))
	if !m.folderCard.open || m.folderCard.mode != folderPick {
		t.Fatal("m did not open the folder list")
	}
	// prod, lab, No folder, New folder…: the cursor starts on No folder, where c is.
	if got := m.folderCard.choices[m.folderCard.cursor].label; got != "No folder" {
		t.Fatalf("list starts on %q, want No folder", got)
	}
	m.handleKey(key(t, "up")) // lab
	m.handleKey(key(t, "enter"))
	if m.folderCard.open {
		t.Fatal("the card stayed up")
	}
	if g := groupOf(t, m, "c"); g != "lab" {
		t.Fatalf("c is in %q, want lab", g)
	}
	wantRows(t, m, "#prod", "a", "b", "#lab", "c")
	if h, _ := m.selectedHost(); h.Alias != "c" {
		t.Fatalf("cursor on %q, want it to follow c", h.Alias)
	}
}

// New folder… in the list asks for a name and moves the host into the folder it makes.
func TestMoveIntoNewFolder(t *testing.T) {
	m := folderModel(t)
	m.cursor = 0 // a
	m.handleKey(key(t, "m"))
	for m.folderCard.choices[m.folderCard.cursor].label != "New folder…" {
		m.handleKey(key(t, "down"))
	}
	m.handleKey(key(t, "enter"))
	if m.folderCard.mode != folderName {
		t.Fatal("New folder… did not ask for a name")
	}
	typeRunes(t, m, "dev")
	m.handleKey(key(t, "enter"))
	if g := groupOf(t, m, "a"); g != "dev" {
		t.Fatalf("a is in %q, want dev", g)
	}
	if got := m.st.Folders(); joined(got) != "prod,lab,dev" {
		t.Fatalf("folders = %v", got)
	}
}

// N adds an empty folder and stands the cursor on it.
func TestNewFolderKey(t *testing.T) {
	m := folderModel(t)
	m.handleKey(key(t, "N"))
	typeRunes(t, m, "  staging ")
	m.handleKey(key(t, "enter"))
	if got := m.st.Folders(); joined(got) != "prod,lab,staging" {
		t.Fatalf("folders = %v", got)
	}
	if f, _ := m.selectedFolder(); f != "staging" {
		t.Fatalf("cursor on folder %q, want staging", f)
	}
}

// e on a heading renames the folder, its hosts with it.
func TestRenameFolderFromHeading(t *testing.T) {
	m := folderModel(t)
	m.cursorFolder = "prod"
	m.handleKey(key(t, "e"))
	if m.folderCard.buf != "prod" {
		t.Fatalf("rename starts from %q, want prod", m.folderCard.buf)
	}
	m.handleKey(key(t, "ctrl+u"))
	typeRunes(t, m, "live")
	m.handleKey(key(t, "enter"))
	if g := groupOf(t, m, "a"); g != "live" {
		t.Fatalf("a is in %q, want live", g)
	}
	if f, _ := m.selectedFolder(); f != "live" {
		t.Fatalf("cursor on %q, want the renamed folder", f)
	}
}

// x on a heading asks first, then the folder goes and its hosts move out.
func TestDeleteFolderFromHeading(t *testing.T) {
	m := folderModel(t)
	m.cursorFolder = "prod"
	m.handleKey(key(t, "x"))
	if m.folderCard.mode != folderDelete || m.folderCard.members != 2 {
		t.Fatalf("x on prod: mode %v members %d", m.folderCard.mode, m.folderCard.members)
	}
	if !strings.Contains(m.renderFolderCard(), "2 hosts move out") {
		t.Fatalf("the question does not say what happens to the hosts:\n%s", m.renderFolderCard())
	}
	m.handleKey(key(t, "n"))
	if got := m.st.Folders(); joined(got) != "prod,lab" {
		t.Fatalf("n deleted it: %v", got)
	}
	m.handleKey(key(t, "x"))
	m.handleKey(key(t, "y"))
	if got := m.st.Folders(); joined(got) != "lab" {
		t.Fatalf("folders = %v", got)
	}
	if g := groupOf(t, m, "a"); g != "" {
		t.Fatalf("a is still in %q", g)
	}
	if m.cursorFolder != "" {
		t.Fatalf("cursor still on the deleted folder %q", m.cursorFolder)
	}
}

// shift+j on a heading moves the folder down among the folders.
func TestMoveFolderFromHeading(t *testing.T) {
	m := folderModel(t)
	m.cursorFolder = "prod"
	m.handleKey(key(t, "J"))
	if got := m.st.Folders(); joined(got) != "lab,prod" {
		t.Fatalf("folders = %v", got)
	}
	wantRows(t, m, "#lab", "#prod", "a", "b", "#HOSTS", "c")
	if f, _ := m.selectedFolder(); f != "prod" {
		t.Fatalf("cursor on %q, want it to ride prod", f)
	}
}

// In manual order shift+j moves a host within its folder; in frecency order it says why not.
func TestMoveHostWithinFolder(t *testing.T) {
	m := folderModel(t)
	m.cursor = 0 // a
	m.handleKey(key(t, "J"))
	if !strings.Contains(m.status, "Host order") {
		t.Fatalf("frecency order: status %q, want it to point at the setting", m.status)
	}

	m.cfg.HostOrder = config.HostOrderManual
	m.applyFilter()
	m.handleKey(key(t, "J"))
	wantRows(t, m, "#prod", "b", "a", "#lab", "#HOSTS", "c")
	if h, _ := m.selectedHost(); h.Alias != "a" {
		t.Fatalf("cursor on %q, want it to ride a", h.Alias)
	}
	// The order is the store's, so hui sees it too, and it outlives a visit.
	if err := m.st.Touch("a"); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	wantRows(t, m, "#prod", "b", "a", "#lab", "#HOSTS", "c")
}

// A filter keeps the sections but drops the folders with no match.
func TestFilterHidesEmptyFolders(t *testing.T) {
	m := folderModel(t)
	m.filter = "a"
	m.applyFilter()
	wantRows(t, m, "#prod", "a")
	m.cursorFolder = "prod"
	m.handleKey(key(t, "J"))
	if got := m.st.Folders(); joined(got) != "prod,lab" {
		t.Fatalf("a folder moved while filtering: %v", got)
	}
}

// The host form's Folder field suggests an existing folder; → takes it.
func TestHostFormSuggestsFolder(t *testing.T) {
	m := folderModel(t)
	m.cursor = 2 // c
	m.openHostFormEdit(m.hosts[m.filtered[2]])
	m.hostForm.cursor = hfGroup
	typeRunes(t, m, "Pr")
	if !strings.Contains(m.renderHostForm(), "od") {
		t.Fatal("no suggestion drawn after the typed start")
	}
	m.handleKey(key(t, "right"))
	// The folder as it is spelled: "Prod" would be a second folder.
	if m.hostForm.buf[hfGroup] != "prod" {
		t.Fatalf("Folder = %q after →, want prod", m.hostForm.buf[hfGroup])
	}
	if hostFormFields[hfGroup].label != "Folder" {
		t.Fatalf("the field is called %q", hostFormFields[hfGroup].label)
	}
}

// The menu on a heading offers the folder's actions, titled with its name.
func TestMenuOnFolderHeading(t *testing.T) {
	m := folderModel(t)
	m.cursorFolder = "lab"
	m.handleKey(key(t, "space"))
	if !m.menu.open || m.menu.alias != "lab" {
		t.Fatalf("menu open %v titled %q", m.menu.open, m.menu.alias)
	}
	var labels []string
	for _, a := range m.menu.items {
		labels = append(labels, a.label)
	}
	if got := joined(labels); !strings.Contains(got, "rename the folder") || !strings.Contains(got, "delete the folder") {
		t.Fatalf("menu = %v", labels)
	}
}

// A full frame with the cursor on a heading: the content area talks about the folder, not
// "no hosts yet", and the footer names the folder keys.
func TestFrameOnFolderHeading(t *testing.T) {
	m := folderModel(t)
	m.layout = layout{width: 120, height: 34, ready: true}
	m.mode = modeList
	m.recomputeLayout()
	m.cursorFolder = "prod"
	frame := ansi.Strip(m.View().Content)
	for _, want := range []string{"a folder of 2 hosts", "rename the folder", "delete folder"} {
		if !strings.Contains(frame, want) {
			t.Errorf("frame lacks %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "No hosts yet") {
		t.Errorf("frame says there are no hosts:\n%s", frame)
	}
}

// A click on a heading takes the cursor there and opens nothing; a right-click opens its menu.
func TestClickFolderHeading(t *testing.T) {
	m := folderModel(t)
	m.layout = layout{width: 100, height: 30, ready: true}
	m.mode = modeList
	m.recomputeLayout()
	y := m.listFirstRow() + 3 // #prod, a, b, #lab
	m.handleMouse(click(4, y))
	if f, ok := m.selectedFolder(); !ok || f != "lab" {
		t.Fatalf("click on the lab heading: folder %q %v", f, ok)
	}
	m.handleMouse(mouseEvt{Mouse: tea.Mouse{X: 4, Y: m.listFirstRow(), Button: tea.MouseRight}, action: actPress})
	if f, _ := m.selectedFolder(); f != "prod" || !m.menu.open || m.menu.alias != "prod" {
		t.Fatalf("right-click on prod: folder %q, menu %v %q", f, m.menu.open, m.menu.alias)
	}
}

// Switching Host order in the settings keeps the cursor on its host.
func TestHostOrderSettingKeepsCursor(t *testing.T) {
	m := folderModel(t)
	m.cursor = 1 // b
	if err := m.st.SetHostOrder("prod", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	m.cursor = 1 // b in frecency order (a, b)
	m.cfg.HostOrder = config.HostOrderManual
	m.applySettings()
	wantRows(t, m, "#prod", "b", "a", "#lab", "#HOSTS", "c")
	if h, _ := m.selectedHost(); h.Alias != "b" {
		t.Fatalf("cursor on %q after the switch, want b", h.Alias)
	}
}

// The menu on a host offers a new folder too.
func TestHostMenuOffersNewFolder(t *testing.T) {
	m := folderModel(t)
	m.cursor = 0
	m.openHostMenu()
	for _, a := range m.menu.items {
		if a.id == keys.FolderAdd {
			return
		}
	}
	t.Fatalf("no new folder in the host menu: %v", m.menu.items)
}

// With no host yet, a new folder is drawn and the cursor stands on it.
func TestFolderShowsWithNoHosts(t *testing.T) {
	m := hostMgmtModel(t)
	m.mode = modeList
	m.handleKey(key(t, "N"))
	typeRunes(t, m, "prod")
	m.handleKey(key(t, "enter"))
	out := ansi.Strip(m.renderList(30, 10))
	if !strings.Contains(out, "PROD") || strings.Contains(out, "No hosts yet") {
		t.Fatalf("the folder is not drawn:\n%s", out)
	}
	if f, ok := m.selectedFolder(); !ok || f != "prod" {
		t.Fatalf("cursor on folder %q %v, want prod", f, ok)
	}
	m.handleKey(key(t, "x"))
	m.handleKey(key(t, "y"))
	if len(m.st.Folders()) != 0 {
		t.Fatalf("folders = %v after deleting the only one", m.st.Folders())
	}
	if out := ansi.Strip(m.renderList(30, 10)); !strings.Contains(out, "No hosts yet") {
		t.Fatalf("empty list not drawn:\n%s", out)
	}
}

// A name that is a folder in another case is that folder: moved into, never made twice.
func TestFolderNamesIgnoreCase(t *testing.T) {
	m := folderModel(t)
	m.cursor = 2 // c
	m.openMovePicker(m.hosts[m.filtered[2]])
	m.folderCard.mode = folderName
	typeRunes(t, m, "PROD")
	m.handleKey(key(t, "enter"))
	if g := groupOf(t, m, "c"); g != "prod" {
		t.Fatalf("c is in %q, want the existing prod", g)
	}
	if got := m.st.Folders(); joined(got) != "prod,lab" {
		t.Fatalf("folders = %v", got)
	}

	m.handleKey(key(t, "N"))
	typeRunes(t, m, "Lab")
	m.handleKey(key(t, "enter"))
	if !m.folderCard.open || !strings.Contains(m.status, "already exists") {
		t.Fatalf("new folder Lab: card %v, status %q", m.folderCard.open, m.status)
	}
	m.closeFolderCard()

	m.openFolderRename("lab")
	m.handleKey(key(t, "ctrl+u"))
	typeRunes(t, m, "Prod")
	m.handleKey(key(t, "enter"))
	if !strings.Contains(m.status, "already exists") {
		t.Fatalf("rename lab to Prod: status %q", m.status)
	}
	// A folder may change its own case.
	m.handleKey(key(t, "ctrl+u"))
	typeRunes(t, m, "LAB")
	m.handleKey(key(t, "enter"))
	if got := m.st.Folders(); joined(got) != "prod,LAB" {
		t.Fatalf("folders = %v", got)
	}
}

// On a heading the palette offers a new folder once.
func TestPaletteOnHeadingHasNewFolderOnce(t *testing.T) {
	m := folderModel(t)
	m.cursorFolder = "lab"
	n := 0
	for _, a := range m.contextActions() {
		if a.id == keys.FolderAdd {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("new folder offered %d times", n)
	}
}

// A pinned host still shows its reorder keys while a filter is up: they still work there.
func TestPinnedReorderHintThroughFilter(t *testing.T) {
	m := folderModel(t)
	if err := m.st.SetPinned("a", true); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	m.filter = "a"
	m.applyFilter()
	m.cursor = 0
	if !canMoveHost(m) {
		t.Fatal("a pinned host can't be moved through a filter")
	}
}

// The details count the pinned members and say where they are.
func TestFolderDetailsCountPinned(t *testing.T) {
	m := folderModel(t)
	if err := m.st.SetPinned("b", true); err != nil {
		t.Fatal(err)
	}
	m.reloadHosts()
	if got := ansi.Strip(m.renderFolderDetails("prod", 80)); !strings.Contains(got, "2 hosts, 1 pinned") {
		t.Fatalf("details:\n%s", got)
	}
}

// A filter of spaces filters nothing, so moving still works.
func TestBlankFilterDoesNotBlockMoves(t *testing.T) {
	m := folderModel(t)
	m.filter = "  "
	m.applyFilter()
	m.cursorFolder = "prod"
	m.handleKey(key(t, "J"))
	if got := m.st.Folders(); joined(got) != "lab,prod" {
		t.Fatalf("folders = %v, status %q", got, m.status)
	}
}
