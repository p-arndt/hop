package store

// Folders and manual order. A folder is a host's Group; the ordered folder list lives in the
// metadata sidecar so an empty folder survives. Each host carries Order, dense and 1-based
// within its group ("" included), which a frontend can sort by instead of frecency.
// Hosts() keeps its frecency order; manual order is data, not a second sort.

import (
	"fmt"
	"regexp"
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
	if jump, ok := s.meta.FolderJumps[oldName]; ok {
		delete(s.meta.FolderJumps, oldName)
		s.meta.FolderJumps[newName] = jump
	}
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
	delete(s.meta.FolderJumps, name)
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
	for name := range s.meta.FolderJumps {
		if s.folderIndex(name) < 0 || strings.TrimSpace(s.meta.FolderJumps[name]) == "" {
			delete(s.meta.FolderJumps, name)
		}
	}

	for g := range groups {
		for i, alias := range s.groupOrder(g) {
			s.find(alias).Order = i + 1
		}
	}
}

// FolderProxyJump returns the folder's jump host, blank when it has none.
func (s *Store) FolderProxyJump(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.FolderJumps[name]
}

// SetFolderProxyJump sets the jump host the folder's hosts go through when they set neither a
// ProxyJump nor a ProxyCommand of their own; blank clears it. The value is a ProxyJump:
// a host alias or [user@]host[:port]. The jump host itself never inherits it, so it can't loop.
// hop.config carries it as one Host block per folder after the hosts, so plain ssh agrees.
func (s *Store) SetFolderProxyJump(name, jump string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.folderIndex(name) < 0 {
		return fmt.Errorf("folder jump host: no such folder %q", name)
	}
	jump = strings.TrimSpace(jump)
	if strings.EqualFold(jump, "none") {
		jump = ""
	}
	if err := ValidateJump(jump); jump != "" && err != nil {
		return err
	}
	if jump == "" {
		delete(s.meta.FolderJumps, name)
	} else {
		if s.meta.FolderJumps == nil {
			s.meta.FolderJumps = map[string]string{}
		}
		s.meta.FolderJumps[name] = jump
	}
	return s.persist()
}

// folderJumpFor is the jump host h's folder lends it: blank outside a folder, and blank for the
// folder's own jump host. Callers hold s.mu.
func (s *Store) folderJumpFor(h Host) string {
	if h.Group == "" {
		return ""
	}
	jump := s.meta.FolderJumps[h.Group]
	if jump == "" {
		return ""
	}
	name := jumpHostName(jump)
	if strings.EqualFold(name, h.Alias) || strings.EqualFold(name, h.HostName) {
		return ""
	}
	return jump
}

// folderBlocks lists, per folder in folder order, the members that take its jump host: those
// that set no ProxyJump or ProxyCommand of their own. Callers hold s.mu.
func (s *Store) folderBlocks() []folderBlock {
	var out []folderBlock
	for _, name := range s.meta.Folders {
		jump := s.meta.FolderJumps[name]
		if jump == "" {
			continue
		}
		b := folderBlock{Name: name, ProxyJump: jump}
		for _, alias := range s.groupOrder(name) {
			h := s.find(alias)
			if strings.TrimSpace(h.ProxyJump) == "" && strings.TrimSpace(h.ProxyCommand) == "" &&
				s.folderJumpFor(*h) != "" {
				b.Aliases = append(b.Aliases, alias)
			}
		}
		if len(b.Aliases) > 0 {
			out = append(out, b)
		}
	}
	return out
}

// jumpPattern is one [user@]host[:port], host bracketed when it is an IPv6 literal. Nothing ssh
// would read as a comment, a quote, an option or a second hop: the value is written into
// hop.config, which ~/.ssh/config includes, so one bad value would break ssh for every host.
var jumpPattern = regexp.MustCompile(`^(?:[A-Za-z0-9._][A-Za-z0-9._+-]*@)?(?:[A-Za-z0-9_][A-Za-z0-9._-]*|\[[0-9A-Fa-f:.%A-Za-z]+\])(?::[0-9]{1,5})?$`)

// ValidateJump reports whether v is a single jump host, [user@]host[:port], fit for a folder.
// A chain (a,b) is refused: hop dials only the first hop, ssh all of them.
func ValidateJump(v string) error {
	if strings.Contains(v, ",") {
		return fmt.Errorf("folder jump host must be a single host, not a chain")
	}
	if !jumpPattern.MatchString(v) {
		return fmt.Errorf("folder jump host must look like host, user@host or host:port")
	}
	return nil
}

// replaceJumpHost swaps the host part of a single-hop jump value, keeping user and port.
func replaceJumpHost(v, host string) string {
	user, rest := "", v
	if i := strings.LastIndexByte(rest, '@'); i >= 0 {
		user, rest = rest[:i+1], rest[i+1:]
	}
	port := ""
	if strings.HasPrefix(rest, "[") {
		if end := strings.IndexByte(rest, ']'); end >= 0 {
			port = rest[end+1:]
		}
	} else if i := strings.LastIndexByte(rest, ':'); i >= 0 && !strings.Contains(rest[:i], ":") {
		port = rest[i:]
	}
	return user + host + port
}

// healInherited undoes what a build from before folder jump hosts did to a host that inherited
// one: it read the folder's block as the host's own ProxyJump and wrote it back. A host the last
// write recorded as inheriting, still in its folder with the folder's exact value, inherits
// again. Callers hold s.mu.
func (s *Store) healInherited() {
	for _, alias := range s.meta.Inherit {
		h := s.find(alias)
		if h == nil || h.ProxyJump == "" {
			continue
		}
		if jump := s.folderJumpFor(*h); jump != "" && strings.TrimSpace(h.ProxyJump) == jump {
			h.ProxyJump = ""
		}
	}
}

// jumpHostName is the host part of a ProxyJump value: the first hop of a chain, without user
// or port. It is what decides whether a host is its folder's own jump host.
func jumpHostName(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = v[:i]
	}
	if i := strings.LastIndexByte(v, '@'); i >= 0 {
		v = v[i+1:]
	}
	if strings.HasPrefix(v, "[") {
		if end := strings.IndexByte(v, ']'); end >= 0 {
			return v[1:end]
		}
		return v
	}
	if i := strings.LastIndexByte(v, ':'); i >= 0 && !strings.Contains(v[:i], ":") {
		v = v[:i]
	}
	return v
}

// EffectiveProxyJump is the jump host a dial goes through, blank for none. The host's own
// ProxyJump wins ("none" turns it off); a host with its own ProxyCommand keeps it, as plain ssh
// does when the folder's ProxyJump comes later in the file; otherwise the folder's applies.
func (h Host) EffectiveProxyJump() string {
	own := strings.TrimSpace(h.ProxyJump)
	switch {
	case strings.EqualFold(own, "none"):
		return ""
	case own != "":
		return own
	case strings.TrimSpace(h.ProxyCommand) != "":
		return ""
	}
	return strings.TrimSpace(h.FolderProxyJump)
}
