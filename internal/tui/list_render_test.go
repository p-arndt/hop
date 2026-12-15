package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/p-arndt/hop/pkg/config"
	"github.com/p-arndt/hop/pkg/store"
)

func TestRenderStripsControlSequencesFromHostFields(t *testing.T) {
	evil := store.Host{
		Alias:    "web\x1b]0;pwned\x07one",
		HostName: "host\x1b[2Jname",
		User:     "de\x1bploy",
	}

	m := &model{hosts: []store.Host{evil}, sessions: map[string]*session{}, connecting: map[string]bool{}, highlights: map[int][]int{}, layout: layout{width: 120, height: 34, ready: true}}
	m.applyFilter()
	m.recomputeLayout()

	row := m.renderRow(evil, nil, false, 60)
	card := m.renderDetails(60)

	for _, tc := range []struct {
		name, out string
	}{
		{"renderRow", row},
		{"renderDetails", card},
	} {
		if strings.Contains(tc.out, "\x1b]") {
			t.Errorf("%s leaked an OSC escape:\n%q", tc.name, tc.out)
		}
		if strings.Contains(tc.out, "\x1b]0;pwned\x07") {
			t.Errorf("%s leaked the injected title sequence:\n%q", tc.name, tc.out)
		}
		if strings.Contains(tc.out, "\x1b[2J") {
			t.Errorf("%s leaked the injected clear-screen sequence:\n%q", tc.name, tc.out)
		}
		// The escape bytes are stripped; the field is not blanked.
		if !strings.Contains(tc.out, "web") || !strings.Contains(tc.out, "one") {
			t.Errorf("%s dropped the printable alias remainder:\n%q", tc.name, tc.out)
		}
		// The sidebar row names the host by its alias alone; the details spell out the rest.
		if tc.name == "renderDetails" && (!strings.Contains(tc.out, "host") || !strings.Contains(tc.out, "name")) {
			t.Errorf("%s dropped the printable hostname remainder:\n%q", tc.name, tc.out)
		}
		if strings.ContainsRune(tc.out, '\x07') {
			t.Errorf("%s leaked a BEL byte:\n%q", tc.name, tc.out)
		}
	}
}

// The hit offsets do not shift when control characters are stripped.
func TestHighlightStripsControlCharsButKeepsMatches(t *testing.T) {
	// "we" + ESC + "b1": the 'w' and 'e' are matched; the ESC sits at byte 2.
	alias := "we\x1bb1"
	hits := []int{0, 1}

	out := highlight(alias, hits, aliasStyle, matchStyle)

	// lipgloss escapes are always followed by '[', so assert on the injected byte's context.
	if strings.Contains(out, "\x1bb1") {
		t.Errorf("highlight leaked the raw control char:\n%q", out)
	}
	if !strings.Contains(out, "w") || !strings.Contains(out, "e") {
		t.Errorf("highlight dropped a matched character:\n%q", out)
	}
	if !strings.Contains(out, "b1") {
		t.Errorf("highlight dropped the printable remainder:\n%q", out)
	}
}

func TestDetailsShowDescriptionUnderTitle(t *testing.T) {
	h := store.Host{Alias: "nas", HostName: "192.168.1.40", Description: "Synology\x1b[2J in the basement"}
	m := &model{hosts: []store.Host{h}, sessions: map[string]*session{}, connecting: map[string]bool{}, highlights: map[int][]int{}, layout: layout{width: 120, height: 34, ready: true}}
	m.applyFilter()
	m.recomputeLayout()

	card := m.renderDetails(60)
	if strings.Contains(card, "\x1b[2J") {
		t.Fatalf("description leaked a control sequence:\n%q", card)
	}
	desc := strings.Index(card, "in the basement")
	if desc < 0 {
		t.Fatalf("details lack the description:\n%s", card)
	}
	if host := strings.Index(card, "192.168.1.40"); host < desc {
		t.Fatalf("description should come before the host facts:\n%s", card)
	}

	h.Description = ""
	m.hosts = []store.Host{h}
	m.applyFilter()
	if strings.Contains(m.renderDetails(60), "basement") {
		t.Fatal("an empty description still rendered")
	}
}

func TestRowShowsDescriptionWhenThereIsRoom(t *testing.T) {
	m := &model{sessions: map[string]*session{}, connecting: map[string]bool{}, highlights: map[int][]int{}, layout: layout{width: 120, height: 34, ready: true}}
	m.cfg.Descriptions = config.DescriptionsInline

	ip := store.Host{Alias: "192.168.1.40", Description: "Synology NAS in the basement"}
	row := m.renderRow(ip, nil, false, 30)
	if !strings.Contains(row, "Synology") {
		t.Fatalf("short alias should leave room for the description:\n%q", row)
	}
	if got := lipgloss.Width(row); got != 30 {
		t.Fatalf("row is %d cells wide, want 30:\n%q", got, row)
	}

	long := store.Host{Alias: "a-very-long-alias-that-fills-it", Description: "Synology"}
	if row := m.renderRow(long, nil, false, 30); strings.Contains(row, "Syn") {
		t.Fatalf("no room, yet the description was drawn:\n%q", row)
	}
}

func TestDescriptionsBelowAddAFullLineTheCursorSkips(t *testing.T) {
	hosts := []store.Host{
		{Alias: "allthing.eu", Description: "my allthing server on the VPS"},
		{Alias: "homecloud"},
	}
	m := &model{hosts: hosts, sessions: map[string]*session{}, connecting: map[string]bool{}, highlights: map[int][]int{}, layout: layout{width: 120, height: 34, ready: true}}
	m.applyFilter()
	m.recomputeLayout()

	if len(m.rows) != 3 || !m.rows[1].desc {
		t.Fatalf("want host, description, host rows; got %+v", m.rows)
	}
	if out := m.renderRows(30, 10); !strings.Contains(out, "my allthing server") {
		t.Fatalf("description line missing or cut short:\n%s", out)
	}

	m.stepCursor(1)
	if h, _ := m.selectedHost(); h.Alias != "homecloud" {
		t.Fatalf("one step down should skip the description line, got %q", h.Alias)
	}

	m.cfg.Descriptions = config.DescriptionsOff
	m.buildRows()
	if len(m.rows) != 2 {
		t.Fatalf("off should draw no description row; got %+v", m.rows)
	}
	if out := m.renderRows(30, 10); strings.Contains(out, "allthing server") {
		t.Fatalf("off still drew the description:\n%s", out)
	}
}
