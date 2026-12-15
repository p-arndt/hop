package store

import (
	"path/filepath"
	"reflect"
	"testing"
)

// openAt opens a store at a fixed path, so a test can reopen it.
func openAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := OpenAt(path, "")
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addHosts(t *testing.T, s *Store, group string, aliases ...string) {
	t.Helper()
	for _, a := range aliases {
		if _, err := s.Add(Host{Alias: a, HostName: a + ".example", Group: group}); err != nil {
			t.Fatalf("Add %s: %v", a, err)
		}
	}
}

// manual returns group's aliases sorted by Order.
func manual(t *testing.T, s *Store, group string) []string {
	t.Helper()
	hosts, err := s.Hosts()
	if err != nil {
		t.Fatalf("Hosts: %v", err)
	}
	byOrder := map[int]string{}
	n := 0
	for _, h := range hosts {
		if h.Group != group {
			continue
		}
		if h.Order < 1 {
			t.Fatalf("host %s has Order %d", h.Alias, h.Order)
		}
		if prev, dup := byOrder[h.Order]; dup {
			t.Fatalf("hosts %s and %s share Order %d", prev, h.Alias, h.Order)
		}
		byOrder[h.Order] = h.Alias
		n++
	}
	out := make([]string, n)
	for i := range out {
		a, ok := byOrder[i+1]
		if !ok {
			t.Fatalf("group %q order not dense: %v", group, byOrder)
		}
		out[i] = a
	}
	return out
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestNewHostsAppendToTheirFolder(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "prod", "b", "a", "c")
	addHosts(t, s, "", "x")

	eq(t, "prod", manual(t, s, "prod"), []string{"b", "a", "c"})
	eq(t, "ungrouped", manual(t, s, ""), []string{"x"})
	eq(t, "folders", s.Folders(), []string{"prod"})
}

func TestEmptyFolderSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hop.config")
	s := openAt(t, path)
	if err := s.AddFolder("  lab "); err != nil {
		t.Fatalf("AddFolder: %v", err)
	}
	if err := s.AddFolder("lab"); err == nil {
		t.Fatal("AddFolder duplicate: want error")
	}
	if err := s.AddFolder(" "); err == nil {
		t.Fatal("AddFolder blank: want error")
	}
	eq(t, "folders", openAt(t, path).Folders(), []string{"lab"})
}

func TestUnlistedGroupAppearsAtEnd(t *testing.T) {
	s := newStore(t)
	if err := s.AddFolder("zeta"); err != nil {
		t.Fatal(err)
	}
	// An edit form (or a hand-edited sidecar) can name a group nobody created as a folder.
	addHosts(t, s, "beta", "h1")
	addHosts(t, s, "alpha", "h2")
	eq(t, "folders", s.Folders(), []string{"zeta", "beta", "alpha"})
}

func TestSetHostOrderWithinAndAcrossFolders(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "prod", "a", "b", "c")
	addHosts(t, s, "dev", "d")

	if err := s.SetHostOrder("prod", []string{"c", "a"}); err != nil {
		t.Fatalf("SetHostOrder: %v", err)
	}
	eq(t, "prod", manual(t, s, "prod"), []string{"c", "a", "b"})

	// Moving b into dev ahead of d; prod closes the gap.
	if err := s.SetHostOrder("dev", []string{"b", "d"}); err != nil {
		t.Fatalf("SetHostOrder: %v", err)
	}
	eq(t, "dev", manual(t, s, "dev"), []string{"b", "d"})
	eq(t, "prod", manual(t, s, "prod"), []string{"c", "a"})

	// Into a new folder, which is created at the end.
	if err := s.SetHostOrder("lab", []string{"d"}); err != nil {
		t.Fatalf("SetHostOrder: %v", err)
	}
	eq(t, "folders", s.Folders(), []string{"prod", "dev", "lab"})

	if err := s.SetHostOrder("prod", []string{"nope"}); err == nil {
		t.Fatal("SetHostOrder unknown host: want error")
	}
}

func TestEditMovingFolderAppendsAtEnd(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "prod", "a", "b")
	addHosts(t, s, "dev", "c")
	if err := s.SetHostOrder("prod", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upsert(Host{Alias: "c", HostName: "c.example", Group: "prod"}); err != nil {
		t.Fatal(err)
	}
	eq(t, "prod", manual(t, s, "prod"), []string{"b", "a", "c"})
	// An edit that keeps the folder keeps the place.
	if _, err := s.Upsert(Host{Alias: "b", HostName: "b2.example", Group: "prod"}); err != nil {
		t.Fatal(err)
	}
	eq(t, "prod", manual(t, s, "prod"), []string{"b", "a", "c"})
}

func TestRenameFolder(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "prod", "a", "b")
	addHosts(t, s, "dev", "c")
	if err := s.SetHostOrder("prod", []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}

	if err := s.RenameFolder("prod", "dev"); err == nil {
		t.Fatal("RenameFolder onto existing: want error")
	}
	eq(t, "prod untouched", manual(t, s, "prod"), []string{"b", "a"})

	if err := s.RenameFolder("prod", " live "); err != nil {
		t.Fatalf("RenameFolder: %v", err)
	}
	eq(t, "folders", s.Folders(), []string{"live", "dev"})
	eq(t, "live", manual(t, s, "live"), []string{"b", "a"})

	if err := s.RenameFolder("missing", "x"); err == nil {
		t.Fatal("RenameFolder missing: want error")
	}
}

func TestDeleteFolderKeepsHosts(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "", "x")
	addHosts(t, s, "prod", "a", "b")
	if err := s.DeleteFolder("prod"); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}
	eq(t, "folders", s.Folders(), nil)
	eq(t, "ungrouped", manual(t, s, ""), []string{"x", "a", "b"})
	if err := s.DeleteFolder("prod"); err == nil {
		t.Fatal("DeleteFolder twice: want error")
	}
}

func TestSetFolderOrder(t *testing.T) {
	s := newStore(t)
	for _, f := range []string{"a", "b", "c"} {
		if err := s.AddFolder(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetFolderOrder([]string{"c", "a"}); err != nil {
		t.Fatalf("SetFolderOrder: %v", err)
	}
	eq(t, "folders", s.Folders(), []string{"c", "a", "b"})
	if err := s.SetFolderOrder([]string{"zzz"}); err == nil {
		t.Fatal("SetFolderOrder unknown: want error")
	}
}

func TestOrderSurvivesAliasRenameAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hop.config")
	s := openAt(t, path)
	addHosts(t, s, "prod", "a", "b", "c")
	if err := s.SetHostOrder("prod", []string{"c", "b", "a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("b", "bee"); err != nil {
		t.Fatal(err)
	}
	eq(t, "prod", manual(t, openAt(t, path), "prod"), []string{"c", "bee", "a"})
}

func TestDeleteHostClosesGap(t *testing.T) {
	s := newStore(t)
	addHosts(t, s, "prod", "a", "b", "c")
	if err := s.Delete("b"); err != nil {
		t.Fatal(err)
	}
	eq(t, "prod", manual(t, s, "prod"), []string{"a", "c"})
}
