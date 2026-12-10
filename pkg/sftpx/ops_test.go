package sftpx

import (
	"errors"
	"io"
	"path"
	"runtime"
	"testing"
)

// TestOpsGuardsRejectBadPaths checks input validation that must run before the client is touched.
// The zero Client has no sftp connection, so any call that reached it would panic.
func TestOpsGuardsRejectBadPaths(t *testing.T) {
	var c Client
	for _, p := range []string{"", "  ", "/", "/.", "/..", ".", ".."} {
		if err := c.RemoveAll(p); err == nil {
			t.Errorf("RemoveAll(%q) accepted", p)
		}
	}
	if err := c.RemoveAll("/"); !errors.Is(err, errRootPath) {
		t.Errorf("RemoveAll /: %v", err)
	}
	if _, err := c.Stat(""); !errors.Is(err, errEmptyPath) {
		t.Errorf("Stat empty: %v", err)
	}
	if _, _, err := c.Open(""); !errors.Is(err, errEmptyPath) {
		t.Errorf("Open empty: %v", err)
	}
	if w, err := c.Create(""); !errors.Is(err, errEmptyPath) || w != nil {
		t.Errorf("Create empty: %v", err)
	}
	if err := c.WriteFile(" ", nil); !errors.Is(err, errEmptyPath) {
		t.Errorf("WriteFile blank: %v", err)
	}
}

func TestOpsRoundTripAndSymlinkSafety(t *testing.T) {
	c, dir := newTestClient(t, "ops")

	if err := c.Mkdir(path.Join(dir, "tree")); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	w, err := c.Create(path.Join(dir, "tree", "a.txt"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	io.WriteString(w, "hello")
	w.Close()

	e, err := c.Stat(path.Join(dir, "tree", "a.txt"))
	if err != nil || e.IsDir || e.Size != 5 || e.Name != "a.txt" {
		t.Fatalf("Stat = %+v, %v", e, err)
	}
	r, size, err := c.Open(path.Join(dir, "tree", "a.txt"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	data, _ := io.ReadAll(r)
	r.Close()
	if string(data) != "hello" || size != 5 {
		t.Fatalf("Open read %q size %d", data, size)
	}
	if _, _, err := c.Open(path.Join(dir, "tree")); err == nil {
		t.Error("Open of a directory succeeded")
	}

	// A symlink inside the tree points at a directory outside it. RemoveAll must unlink the
	// link and leave the target untouched.
	outside := path.Join(dir, "outside")
	if err := c.Mkdir(outside); err != nil {
		t.Fatalf("Mkdir outside: %v", err)
	}
	writeRemote(t, c, path.Join(outside, "keep.txt"), "keep")
	if err := c.sc.Symlink(outside, path.Join(dir, "tree", "link")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if err := c.RemoveAll(path.Join(dir, "tree")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if existsRemote(c, path.Join(dir, "tree")) {
		t.Error("tree still exists after RemoveAll")
	}
	if readRemote(t, c, path.Join(outside, "keep.txt")) != "keep" {
		t.Error("symlink target was followed and damaged")
	}
}

func TestWriteFileReplacesAndKeepsMode(t *testing.T) {
	c, dir := newTestClient(t, "write")
	p := path.Join(dir, "deploy.sh")
	writeRemote(t, c, p, "old")
	if err := c.sc.Chmod(p, 0o750); err != nil {
		t.Fatalf("Chmod: %v", err)
	}

	if err := c.WriteFile(p, []byte("new content")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got := readRemote(t, c, p); got != "new content" {
		t.Fatalf("content = %q", got)
	}
	// The test server serves the local filesystem; Windows has no unix permission bits to keep.
	if runtime.GOOS != "windows" {
		fi, err := c.sc.Stat(p)
		if err != nil || fi.Mode().Perm() != 0o750 {
			t.Fatalf("mode = %v, %v; want 0750", fi.Mode().Perm(), err)
		}
	}
	entries, err := c.List(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("a temporary file was left behind: %+v, %v", entries, err)
	}

	fresh := path.Join(dir, "new.txt")
	if err := c.WriteFile(fresh, []byte("x")); err != nil || readRemote(t, c, fresh) != "x" {
		t.Fatalf("WriteFile of a new file: %v", err)
	}
	if err := c.WriteFile(dir, []byte("x")); err == nil {
		t.Error("WriteFile over a directory succeeded")
	}
}

// TestPrivateTempIsOwnerOnlyAndExclusive checks the temp file used by WriteFile: it must be
// 0600 before any content is written, and an existing path must never be reused.
func TestPrivateTempIsOwnerOnlyAndExclusive(t *testing.T) {
	c, dir := newTestClient(t, "privtmp")
	tmp := path.Join(dir, ".secret.txt.1.tmp")

	f, err := c.openPrivateTemp(tmp)
	if err != nil {
		t.Fatalf("openPrivateTemp: %v", err)
	}
	f.Close()

	if runtime.GOOS != "windows" {
		fi, err := c.sc.Stat(tmp)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("temp mode = %v, %v; want 0600", fi.Mode().Perm(), err)
		}
	}
	if f, err := c.openPrivateTemp(tmp); err == nil {
		f.Close()
		t.Error("openPrivateTemp reused an existing path")
	}
}
