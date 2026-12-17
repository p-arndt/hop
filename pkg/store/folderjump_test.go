package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func hostOf(t *testing.T, s *Store, alias string) Host {
	t.Helper()
	h, ok, err := s.HostByAlias(alias)
	if err != nil || !ok {
		t.Fatalf("HostByAlias %s: ok=%v err=%v", alias, ok, err)
	}
	return h
}

// folderJumpStore has folder prod with jump "bastion" and four members: one that inherits, one
// with its own jump, one opted out with "none", one with a ProxyCommand; bastion sits in prod too.
func folderJumpStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hop.config")
	s := openAt(t, path)
	for _, h := range []Host{
		{Alias: "bastion", HostName: "bastion.example", Group: "prod"},
		{Alias: "db", HostName: "db.example", Group: "prod"},
		{Alias: "own", HostName: "own.example", Group: "prod", ProxyJump: "other"},
		{Alias: "direct", HostName: "direct.example", Group: "prod", ProxyJump: "none"},
		{Alias: "cmd", HostName: "cmd.example", Group: "prod", ProxyCommand: "nc %h %p"},
		{Alias: "loose", HostName: "loose.example"},
	} {
		if _, err := s.Add(h); err != nil {
			t.Fatalf("Add %s: %v", h.Alias, err)
		}
	}
	if err := s.SetFolderProxyJump("prod", " bastion "); err != nil {
		t.Fatalf("SetFolderProxyJump: %v", err)
	}
	return s, path
}

func TestFolderProxyJumpInheritance(t *testing.T) {
	s, _ := folderJumpStore(t)

	want := map[string]string{
		"bastion": "", // its own folder's jump host: no loop
		"db":      "bastion",
		"own":     "other",
		"direct":  "",
		"cmd":     "",
		"loose":   "",
	}
	for alias, w := range want {
		if got := hostOf(t, s, alias).EffectiveProxyJump(); got != w {
			t.Errorf("%s: EffectiveProxyJump = %q, want %q", alias, got, w)
		}
	}
	if got := hostOf(t, s, "db"); got.ProxyJump != "" || got.FolderProxyJump != "bastion" {
		t.Errorf("db: own %q folder %q, want own blank, folder bastion", got.ProxyJump, got.FolderProxyJump)
	}
	if got := s.FolderProxyJump("prod"); got != "bastion" {
		t.Errorf("FolderProxyJump = %q", got)
	}
	if err := s.SetFolderProxyJump("nope", "x"); err == nil {
		t.Error("SetFolderProxyJump on unknown folder: want error")
	}
	if err := s.SetFolderProxyJump("prod", "a b"); err == nil {
		t.Error("SetFolderProxyJump with a space: want error")
	}
}

func TestFolderProxyJumpExcludesBastionByHostPart(t *testing.T) {
	s, _ := folderJumpStore(t)
	if err := s.SetFolderProxyJump("prod", "admin@bastion:2222"); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, s, "bastion").EffectiveProxyJump(); got != "" {
		t.Errorf("bastion inherits %q, want nothing", got)
	}
	if got := hostOf(t, s, "db").EffectiveProxyJump(); got != "admin@bastion:2222" {
		t.Errorf("db: %q", got)
	}
}

// The folder's jump host must stay the folder's across a rewrite: a host that inherits it must
// not come back from the file with it as its own ProxyJump.
func TestFolderProxyJumpSurvivesReopenWithoutBakingIn(t *testing.T) {
	s, path := folderJumpStore(t)
	if err := s.Touch("db"); err != nil {
		t.Fatal(err)
	}
	r := openAt(t, path)
	db := hostOf(t, r, "db")
	if db.ProxyJump != "" || db.EffectiveProxyJump() != "bastion" {
		t.Fatalf("db after reopen: own %q effective %q", db.ProxyJump, db.EffectiveProxyJump())
	}
	if got := hostOf(t, r, "own").ProxyJump; got != "other" {
		t.Errorf("own after reopen: %q", got)
	}

	// Moving the folder's jump host moves every inheriting host with it.
	if err := r.SetFolderProxyJump("prod", "bastion2"); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, openAt(t, path), "db").EffectiveProxyJump(); got != "bastion2" {
		t.Errorf("db after change: %q", got)
	}

	// Moving the host out of the folder drops what it inherited.
	db.Group = ""
	if _, err := r.Upsert(db); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, openAt(t, path), "db"); got.ProxyJump != "" || got.EffectiveProxyJump() != "" {
		t.Errorf("db out of folder: own %q effective %q", got.ProxyJump, got.EffectiveProxyJump())
	}
}

func TestFolderProxyJumpFollowsRenameAndDelete(t *testing.T) {
	s, _ := folderJumpStore(t)
	if err := s.RenameFolder("prod", "live"); err != nil {
		t.Fatal(err)
	}
	if got := s.FolderProxyJump("live"); got != "bastion" {
		t.Errorf("after rename: %q", got)
	}
	if got := hostOf(t, s, "db").EffectiveProxyJump(); got != "bastion" {
		t.Errorf("db after rename: %q", got)
	}
	if err := s.DeleteFolder("live"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddFolder("live"); err != nil {
		t.Fatal(err)
	}
	if got := s.FolderProxyJump("live"); got != "" {
		t.Errorf("a re-created folder kept the old jump host %q", got)
	}
	if got := hostOf(t, s, "db").EffectiveProxyJump(); got != "" {
		t.Errorf("db after delete: %q", got)
	}
}

func TestFolderProxyJumpClearRemovesBlock(t *testing.T) {
	s, path := folderJumpStore(t)
	if err := s.SetFolderProxyJump("prod", ""); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), folderMarker) {
		t.Errorf("cleared folder still has a block:\n%s", data)
	}
	if got := hostOf(t, s, "db").EffectiveProxyJump(); got != "" {
		t.Errorf("db: %q", got)
	}
}

// Plain ssh reads hop.config through the Include; it must route each host as hop does.
func TestFolderProxyJumpMatchesOpenSSH(t *testing.T) {
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh client")
	}
	s, path := folderJumpStore(t)
	for alias := range map[string]bool{"bastion": true, "db": true, "own": true, "direct": true, "cmd": true, "loose": true} {
		out, err := exec.Command(sshBin, "-G", "-F", path, alias).Output()
		if err != nil {
			t.Fatalf("ssh -G %s: %v", alias, err)
		}
		got := ""
		for _, line := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "proxyjump "); ok {
				got = v
			}
		}
		if strings.EqualFold(got, "none") {
			got = ""
		}
		if want := hostOf(t, s, alias).EffectiveProxyJump(); got != want {
			t.Errorf("%s: ssh -G proxyjump %q, hop %q", alias, got, want)
		}
	}
}

// ~/.ssh/config includes hop.config, so importing it again must not hand the folder's jump host
// to a host as its own.
func TestFolderProxyJumpSurvivesReimportThroughInclude(t *testing.T) {
	s, path := folderJumpStore(t)
	userConfig := filepath.Join(filepath.Dir(path), "config")
	body := "Include " + filepath.ToSlash(path) + "\n\nHost db\n    HostName db.example\n"
	if err := os.WriteFile(userConfig, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportSSHConfig(userConfig); err != nil {
		t.Fatalf("ImportSSHConfig: %v", err)
	}
	if got := hostOf(t, s, "db"); got.ProxyJump != "" || got.EffectiveProxyJump() != "bastion" {
		t.Fatalf("db after re-import: own %q effective %q", got.ProxyJump, got.EffectiveProxyJump())
	}
}

// A hop or hui built before folder jump hosts reads the folder block as db's own ProxyJump and
// writes it back that way, without the block; it rewrites only the "hosts" key of config.json.
// The next build must find db inheriting again, and keep the folder's jump host.
func TestFolderProxyJumpHealsAfterAnOlderBuild(t *testing.T) {
	_, path := folderJumpStore(t)
	old := "Host bastion\n    HostName bastion.example\n\nHost db\n    HostName db.example\n    ProxyJump bastion\n\n" +
		"Host own\n    HostName own.example\n    ProxyJump other\n\nHost direct\n    HostName direct.example\n    ProxyJump none\n\n" +
		"Host cmd\n    HostName cmd.example\n    ProxyCommand nc %h %p\n\nHost loose\n    HostName loose.example\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	r := openAt(t, path)
	if got := r.FolderProxyJump("prod"); got != "bastion" {
		t.Fatalf("folder jump host after an older build: %q", got)
	}
	if got := hostOf(t, r, "db"); got.ProxyJump != "" || got.EffectiveProxyJump() != "bastion" {
		t.Fatalf("db after an older build: own %q effective %q", got.ProxyJump, got.EffectiveProxyJump())
	}
	if got := hostOf(t, r, "own").ProxyJump; got != "other" {
		t.Errorf("own: %q", got)
	}
}

// A host that sets the folder's value itself, on purpose, keeps it as its own.
func TestFolderProxyJumpKeepsADeliberateOwnValue(t *testing.T) {
	s, path := folderJumpStore(t)
	db := hostOf(t, s, "db")
	db.ProxyJump = "bastion"
	if _, err := s.Upsert(db); err != nil {
		t.Fatal(err)
	}
	if got := hostOf(t, openAt(t, path), "db").ProxyJump; got != "bastion" {
		t.Errorf("db own value after reopen: %q", got)
	}
}

func TestFolderProxyJumpValidation(t *testing.T) {
	s, _ := folderJumpStore(t)
	for _, ok := range []string{"bastion", "admin@bastion", "bastion.example.com:2222", "ops-1@10.0.0.1:22", "[fe80::1]:22", "jump_host"} {
		if err := s.SetFolderProxyJump("prod", ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"#bastion", `"bastion`, "-oProxyCommand=x", "a b", "outer,bastion", "user@", "host:port", "bastion;rm", "a@-b"} {
		if err := s.SetFolderProxyJump("prod", bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestFolderProxyJumpFollowsJumpHostRename(t *testing.T) {
	s, path := folderJumpStore(t)
	if err := s.SetFolderProxyJump("prod", "admin@bastion:2222"); err != nil {
		t.Fatal(err)
	}
	if err := s.Rename("bastion", "bastion-eu"); err != nil {
		t.Fatal(err)
	}
	r := openAt(t, path)
	if got := r.FolderProxyJump("prod"); got != "admin@bastion-eu:2222" {
		t.Fatalf("folder jump host after rename: %q", got)
	}
	if got := hostOf(t, r, "bastion-eu").EffectiveProxyJump(); got != "" {
		t.Errorf("renamed bastion inherits %q", got)
	}
	if got := hostOf(t, r, "db").EffectiveProxyJump(); got != "admin@bastion-eu:2222" {
		t.Errorf("db: %q", got)
	}
}
