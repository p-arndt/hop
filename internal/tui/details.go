package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/p-arndt/hop/internal/keys"
	"github.com/p-arndt/hop/pkg/config"
	"github.com/p-arndt/hop/pkg/store"
)

// detailsMaxW keeps the two fact columns close enough to still read as pairs.
const detailsMaxW = 74

// renderDetails is the host under the cursor, shown in the content area with no host in front.
func (m *model) renderDetails(w int) string {
	if folder, ok := m.selectedFolder(); ok {
		return m.renderFolderDetails(folder, w)
	}
	h, ok := m.selectedHost()
	if !ok {
		return m.renderNoHost(w)
	}

	const pad = "  "
	// A column of text, not a banner: keeps a readable measure on a wide pane.
	inner := clamp(w-4, 20, detailsMaxW)

	var b strings.Builder
	b.WriteString("\n")

	// Host fields can arrive from an untrusted SSH config or a paste.
	title := aliasStyle.Render(stripControl(h.Alias))
	badge := m.hostBadge(h)
	gap := max(inner-lipgloss.Width(title)-lipgloss.Width(badge), 1)
	b.WriteString(pad)
	b.WriteString(title)
	b.WriteString(strings.Repeat(" ", gap))
	b.WriteString(badge)
	b.WriteString("\n")
	// The description sits with the name it explains, above the rule and the facts.
	if desc := strings.TrimSpace(stripControl(h.Description)); desc != "" {
		b.WriteString(pad)
		b.WriteString(dimStyle.Render(truncate(desc, inner)))
		b.WriteString("\n")
	}
	b.WriteString(pad)
	b.WriteString(rule(inner))
	b.WriteString("\n\n")

	port := h.Port
	if port == 0 {
		port = 22
	}
	left := [][2]string{
		{"host", fmt.Sprintf("%s:%d", stripControl(h.HostName), port)},
		{"user", stripControl(h.User)},
		{"identity", stripControl(h.IdentityFile)},
	}
	// Only a non-default route earns a row.
	if jump := h.EffectiveProxyJump(); jump != "" {
		if h.ProxyJump == "" {
			jump += " (folder " + h.Group + ")"
		}
		left = append(left, [2]string{"via", stripControl(jump)})
	} else if h.ProxyCommand != "" {
		left = append(left, [2]string{"via", stripControl(h.ProxyCommand)})
	}
	right := [][2]string{
		{"last", relTime(h.LastConnect)},
		{"visits", strconv.Itoa(h.Visits)},
	}
	switch {
	case h.Group != "":
		right = append(right, [2]string{"folder", stripControl(h.Group)})
	case len(h.Tags) > 0:
		right = append(right, [2]string{"tags", stripControl(strings.Join(h.Tags, ", "))})
	}

	colW := inner / 2
	b.WriteString(indent(lipgloss.JoinHorizontal(lipgloss.Top,
		kvColumn(left, colW),
		kvColumn(right, inner-colW),
	), pad))
	b.WriteString("\n")

	// A green dot is a live listener, a hollow one a saved forward not started.
	if len(h.Forwards) > 0 {
		b.WriteString(pad)
		b.WriteString(sectionCap.Render("TUNNELS"))
		b.WriteString("\n")
		limit := min(len(h.Forwards), 4)
		for _, f := range h.Forwards[:limit] {
			dot := idleDot
			if s := m.sessions[h.Alias]; s != nil && !s.dead && s.tunnels[f.ID] != nil {
				dot = connectedDot
			}
			b.WriteString(pad)
			b.WriteString(dot)
			b.WriteString(" ")
			b.WriteString(dimStyle.Render(truncate(forwardText(f), inner-2)))
			b.WriteString("\n")
		}
		if more := len(h.Forwards) - limit; more > 0 {
			b.WriteString(pad)
			b.WriteString(faint.Render(fmt.Sprintf("  … %d more", more)))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	if open := m.openLines(h.Alias, inner); len(open) > 0 {
		b.WriteString(pad)
		b.WriteString(sectionCap.Render("OPEN"))
		b.WriteString("\n")
		for _, l := range open {
			b.WriteString(pad)
			b.WriteString(l)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	// Guidance decides how much of the keyboard the card spells out (see internal/config).
	if m.cfg.Guidance != config.GuidanceKeys {
		as := m.availableHostActions()
		// One grid rather than a second block: a second heading is the first thing cut
		// off on a short pane.
		if m.cfg.Guidance == config.GuidanceGuided {
			as = append(as, m.resolve(keys.List, globalSpecs)...)
		}
		b.WriteString(pad)
		b.WriteString(sectionCap.Render("ACTIONS"))
		b.WriteString("\n")
		b.WriteString(indent(actionGrid(as, inner), pad))
		b.WriteString("\n")
	}

	b.WriteString(pad)
	b.WriteString(keyHint(m.binds.Keycap(keys.Menu), "this host's actions"))
	b.WriteString("  ")
	b.WriteString(keyHint(m.binds.Keycap(keys.Help), "every key hop knows"))

	return clampLines(b.String(), w)
}

// openLines is what is open on alias as the details show it: its tabs numbered as the
// leader's digits count them, then the terminal panel, the one enter goes back to marked.
func (m *model) openLines(alias string, w int) []string {
	s := m.sessions[alias]
	if s == nil {
		return nil
	}
	last, hasLast := m.lastPlace(alias)
	tabs := m.hostTabs(alias)
	var out []string
	line := func(num string, t target, label string) {
		mark := ""
		if hasLast && t == last {
			mark = dimStyle.Render("  ← last")
		}
		room := max(w-lipgloss.Width(num)-lipgloss.Width(mark), 4)
		style := dimStyle
		if s.dead {
			style = faint
		}
		out = append(out, faint.Render(num)+style.Render(truncate(label, room))+mark)
	}
	for i, t := range tabs {
		line(strconv.Itoa(i+1)+" ", t, m.tabLabel(t))
	}
	if s.drawer != nil {
		line("  ", target{alias: alias, kind: targetDrawer}, "▭ terminal")
	}
	if n := len(s.tunnels); n > 0 {
		out = append(out, "  "+dimStyle.Render(fmt.Sprintf("⇄ %d %s", n, plural(n, "tunnel", "tunnels"))))
	}
	return out
}

func (m *model) hostBadge(h store.Host) string {
	switch {
	case m.sessions[h.Alias] != nil && m.sessions[h.Alias].dead:
		return deadDot + " " + redText.Render("connection lost")
	case m.sessions[h.Alias] != nil:
		return connectedDot + " " + greenText.Render("connected")
	case m.connecting[h.Alias]:
		return spinner(m.spinFrame) + " " + yellowText.Render("connecting…")
	default:
		return idleDot + " " + dimStyle.Render("idle")
	}
}

// actionGrid fills the left column first, so the pairs read down the page.
func actionGrid(as []action, w int) string {
	if len(as) == 0 {
		return ""
	}
	rows := (len(as) + 1) / 2

	pairs := make([][2]string, 0, len(as))
	for _, a := range as {
		pairs = append(pairs, [2]string{a.keycap(), a.label})
	}

	colW := w / 2
	return lipgloss.JoinHorizontal(lipgloss.Top,
		keyColumn(pairs[:rows], colW),
		keyColumn(pairs[rows:], w-colW),
	)
}

// renderNoHost describes hop when there is no host under the cursor to describe.
func (m *model) renderNoHost(w int) string {
	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString("  ")
	b.WriteString(aliasStyle.Render("hop"))
	b.WriteString(dimStyle.Render(" — jump between your servers"))
	b.WriteString("\n\n")
	if len(m.hosts) == 0 {
		b.WriteString("  ")
		b.WriteString(dimStyle.Render("No hosts yet. Import the ones you"))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(dimStyle.Render("already have in ~/.ssh/config:"))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(m.hint(keys.List, keys.HostImport, "import ~/.ssh/config"))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(faint.Render("…or "))
		b.WriteString(m.hint(keys.List, keys.HostAdd, "add one by hand"))
		b.WriteString("\n")
	} else {
		b.WriteString("  ")
		b.WriteString(dimStyle.Render("Select a host on the left."))
		b.WriteString("\n\n")
		b.WriteString("  ")
		b.WriteString(m.hint(keys.List, keys.Filter, "filter the list"))
		b.WriteString("\n")
		b.WriteString("  ")
		b.WriteString(keyHint(m.binds.Keycap(keys.Help), "every key hop knows"))
		b.WriteString("\n")
	}
	return clampLines(b.String(), w)
}

// ---- column helpers ----

// kvColumn aligns the labels and drops a pair whose value is empty.
func kvColumn(pairs [][2]string, w int) string {
	labelW := 0
	for _, p := range pairs {
		if p[1] != "" {
			labelW = max(labelW, len(p[0]))
		}
	}

	var lines []string
	for _, p := range pairs {
		if p[1] == "" {
			continue
		}
		label := kvKey.Render(padTo(p[0], labelW))
		value := truncate(p[1], max(w-labelW-2, 1))
		lines = append(lines, padTo(label+"  "+lipgloss.NewStyle().Foreground(colText).Render(value), w))
	}
	return strings.Join(lines, "\n")
}

// keyColumn pads the labels to a common column, since the keycap pills differ in width.
func keyColumn(pairs [][2]string, w int) string {
	capW := 0
	for _, p := range pairs {
		capW = max(capW, lipgloss.Width(kc(p[0])))
	}

	var lines []string
	for _, p := range pairs {
		cell := padTo(kc(p[0]), capW) + " " + dimStyle.Render(p[1])
		lines = append(lines, padTo(cell, w))
	}
	return strings.Join(lines, "\n")
}

// indent prefixes every line of s with pad.
func indent(s, pad string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = pad + ln
	}
	return strings.Join(lines, "\n") + "\n"
}

// renderFolderDetails is the content area with the cursor on a folder's heading: what it
// holds and what the keys do to it here.
func (m *model) renderFolderDetails(folder string, w int) string {
	n, pinned := 0, 0
	for _, h := range m.hosts {
		if h.Group == folder {
			n++
			if h.Pinned {
				pinned++
			}
		}
	}
	inner := clamp(w-4, 20, detailsMaxW)
	var b strings.Builder
	b.WriteString("\n  ")
	b.WriteString(aliasStyle.Render(truncate(stripControl(folder), inner)))
	b.WriteString("\n  ")
	b.WriteString(faint.Render(strings.Repeat("─", inner)))
	b.WriteString("\n\n  ")
	what := "an empty folder: m on a host moves it here"
	if n > 0 {
		what = fmt.Sprintf("a folder of %d %s", n, plural(n, "host", "hosts"))
	}
	if pinned > 0 {
		// The heading counts only the hosts under it; a pinned one shows under PINNED.
		what += fmt.Sprintf(", %d pinned and shown under PINNED", pinned)
	}
	b.WriteString(dimStyle.Render(truncate(what, inner)))
	b.WriteString("\n\n")
	for _, a := range m.availableHostActions() {
		b.WriteString("  ")
		b.WriteString(truncate(keyHint(a.keycap(), a.label), inner))
		b.WriteString("\n")
	}
	return b.String()
}
