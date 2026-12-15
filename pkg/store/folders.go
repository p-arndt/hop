package store

// Folders and manual order. A folder is a host's Group; the ordered folder list lives in the
// metadata sidecar so an empty folder survives. Each host carries Order, dense and 1-based
// within its group ("" included), which a frontend can sort by instead of frecency.
// Hosts() keeps its frecency order; manual order is data, not a second sort.

import (
	"fmt"
	"sort"
	"strings"
)

// Folders returns the folder names in their stored order, empty folders included.
func (s *Store) Folders() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.meta.Folders...)
}

// AddFolder appends an empty folder; the name is trimmed and must be new.
func (s *Store) AddFolder(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = strings.TrimSpace(name)
	if err := s.checkNewFolder(name); err != nil {
		return err
	}
	s.meta.Folders = append(s.meta.Folders, name)
	return s.persist()
}

// RenameFolder renames a folder in place and moves every member host with it.
func (s *Store) RenameFolder(oldName, newName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	newName = strings.TrimSpace(newName)
	at := s.folderIndex(oldName)
	if at < 0 {
		return fmt.Errorf("rename folder: no such folder %q", oldName)
	}
	if newName == oldName {
		return nil
	}
	if err := s.checkNewFolder(newName); err != nil {
		return err
	}
	s.meta.Folders[at] = newName
	for i := range s.hosts {
		if s.hosts[i].Group == oldName {
			s.hosts[i].Group = newName
		}
	}
	return s.persist()
}

// DeleteFolder removes a folder; its hosts lose their group and go to the end of the
// ungrouped hosts. No host is deleted.
func (s *Store) DeleteFolder(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	at := s.folderIndex(name)
	if at < 0 {
		return fmt.Errorf("delete folder: no such folder %q", name)
	}
	s.meta.Folders = append(s.meta.Folders[:at], s.meta.Folders[at+1:]...)
	members := s.groupOrder(name)
	base := len(s.groupOrder(""))
	for i, alias := range members {
		h := s.find(alias)
		h.Group = ""
		h.Order = base + i + 1
	}
	return s.persist()
}

// SetFolderOrder reorders the folders: the given names first, in that order, then any
// folder not named in its old place. Unknown names are an error.
func (s *Store) SetFolderOrder(names []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(s.meta.Folders))
	for _, n := range names {
		if s.folderIndex(n) < 0 {
			return fmt.Errorf("folder order: no such folder %q", n)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range s.meta.Folders {
		if !seen[n] {
			out = append(out, n)
		}
	}
	s.meta.Folders = out
	return s.persist()
}

// SetHostOrder puts the given hosts into group, in that order, ahead of the group's other
// members, which keep their relative order after them. A new group name becomes a folder at
// the end of the folder list; "" is the ungrouped hosts. Unknown aliases are an error.
func (s *Store) SetHostOrder(group string, aliases []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	group = strings.TrimSpace(group)
	seen := make(map[string]bool, len(aliases))
	order := make([]string, 0, len(aliases))
	for _, a := range aliases {
		if s.find(a) == nil {
			return fmt.Errorf("host order: no such host %q", a)
		}
		if !seen[a] {
			seen[a] = true
			order = append(order, a)
		}
	}
	for _, a := range s.groupOrder(group) {
		if !seen[a] {
			order = append(order, a)
		}
	}
	for i, a := range order {
		h := s.find(a)
		h.Group = group
		h.Order = i + 1
	}
	return s.persist()
}

// checkNewFolder rejects a blank or taken folder name. Callers hold s.mu.
func (s *Store) checkNewFolder(name string) error {
	if name == "" {
		return fmt.Errorf("folder name can't be empty")
	}
	if s.folderIndex(name) >= 0 {
		return fmt.Errorf("folder %q already exists", name)
	}
	return nil
}

// folderIndex is the position of name in the folder list, -1 when absent. Callers hold s.mu.
func (s *Store) folderIndex(name string) int {
	for i, n := range s.meta.Folders {
		if n == name {
			return i
		}
	}
	return -1
}

// groupOrder lists the aliases in group in manual order: placed hosts (Order > 0) by Order,
// then unplaced ones (new, or moved in by an edit) in list order. Callers hold s.mu.
func (s *Store) groupOrder(group string) []string {
	members := make([]Host, 0)
	for _, h := range s.hosts {
		if h.Group == group {
			members = append(members, h)
		}
	}
	sort.SliceStable(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if (a.Order > 0) != (b.Order > 0) {
			return a.Order > 0
		}
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return lessFrecency(a, b)
	})
	out := make([]string, len(members))
	for i, h := range members {
		out[i] = h.Alias
	}
	return out
}

// normalizeFolders makes the folder list cover every host group and renumbers each group's
// Order densely from 1, so unplaced hosts land at the end. Callers hold s.mu.
func (s *Store) normalizeFolders() {
	groups := map[string]bool{}
	for _, h := range s.hosts {
		groups[h.Group] = true
	}
	listed := make(map[string]bool, len(s.meta.Folders))
	folders := make([]string, 0, len(s.meta.Folders))
	for _, n := range s.meta.Folders {
		n = strings.TrimSpace(n)
		if n != "" && !listed[n] {
			listed[n] = true
			folders = append(folders, n)
		}
	}
	var missing []string
	for g := range groups {
		if g != "" && !listed[g] {
			missing = append(missing, g)
		}
	}
	sort.Strings(missing)
	s.meta.Folders = append(folders, missing...)

	for g := range groups {
		for i, alias := range s.groupOrder(g) {
			s.find(alias).Order = i + 1
		}
	}
}
