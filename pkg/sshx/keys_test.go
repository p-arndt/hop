package sshx

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/p-arndt/hop/pkg/store"
)

// writeKey writes an ed25519 key to path, encrypted when passphrase is non-empty.
func writeKey(t *testing.T, path, passphrase string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
}

// fakeHome points os.UserHomeDir at a temp dir; Windows needs %USERPROFILE% set too.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestKeyAuthUsesIdentityFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "custom_key")
	writeKey(t, path, "")

	signers, skipped := keySigners(ks(path), nil)
	if len(signers) != 1 {
		t.Fatalf("len(signers) = %d, want 1 for %s (skipped: %v)", len(signers), path, skipped)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v, want none", skipped)
	}
}

// ssh_config stores ~-paths verbatim, so they have to resolve.
func TestKeyAuthExpandsTilde(t *testing.T) {
	home := fakeHome(t)
	writeKey(t, filepath.Join(home, ".ssh", "work_key"), "")

	signers, skipped := keySigners(ks("~/.ssh/work_key"), nil)
	if len(signers) != 1 {
		t.Fatalf("len(signers) = %d, want 1 for ~-path (skipped: %v)", len(signers), skipped)
	}
}

func TestKeyAuthFallsBackToDefaultKeys(t *testing.T) {
	home := fakeHome(t)
	writeKey(t, filepath.Join(home, ".ssh", "id_ed25519"), "")

	signers, _ := keySigners(ks(""), nil)
	if len(signers) != 1 {
		t.Fatalf("len(signers) = %d, want 1 default key from ~/.ssh", len(signers))
	}
}

func TestKeyAuthNoKeysIsSilent(t *testing.T) {
	fakeHome(t)

	signers, skipped := keySigners(ks(""), nil)
	if len(signers) != 0 {
		t.Fatalf("len(signers) = %d, want 0 with no keys on disk", len(signers))
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v, want none for absent default keys", skipped)
	}
}

func TestKeyAuthReportsPassphraseProtectedKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locked_key")
	writeKey(t, path, "hunter2")

	signers, skipped := keySigners(ks(path), nil)
	if len(signers) != 0 {
		t.Fatal("keySigners used a passphrase-protected key")
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "ssh-add") {
		t.Fatalf("skipped = %v, want one entry mentioning ssh-add", skipped)
	}
}

func TestKeyAuthReportsMissingIdentityFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent_key")

	signers, skipped := keySigners(ks(path), nil)
	if len(signers) != 0 {
		t.Fatal("keySigners returned a signer for a nonexistent identity file")
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "no such file") {
		t.Fatalf("skipped = %v, want one entry reporting the missing file", skipped)
	}
}

// Regression: an empty agent (macOS launchd) plus a key on disk must still authenticate.
func TestAuthMethodsUsesKeysWithoutAgent(t *testing.T) {
	home := fakeHome(t)
	writeKey(t, filepath.Join(home, ".ssh", "id_ed25519"), "")
	disableAgent(t)

	auths, _, err := authMethods(store.Host{HostName: "example.com"}, nil)
	if err != nil {
		t.Fatalf("authMethods: %v", err)
	}
	if len(auths) != 1 {
		t.Fatalf("len(auths) = %d, want 1 combined publickey method", len(auths))
	}
}

func TestAuthMethodsErrorsWithNoAgentAndNoKeys(t *testing.T) {
	fakeHome(t)
	disableAgent(t)

	auths, _, err := authMethods(store.Host{HostName: "example.com"}, nil)
	if err == nil {
		t.Fatalf("authMethods succeeded with no agent and no keys (got %d methods)", len(auths))
	}
	if !strings.Contains(err.Error(), "ssh-add") {
		t.Fatalf("error %q does not tell the user how to fix it", err)
	}
}

// ---- passphrase-protected keys ----

func TestKeySignersOffersLockedKeyWithPrompter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked_key")
	writeKey(t, path, "hunter2")

	p := &recordingPrompter{answers: []string{"hunter2"}}
	signers, skipped := keySigners(ks(path), p)
	if len(signers) != 1 || len(skipped) != 0 {
		t.Fatalf("signers = %d, skipped = %v; want the locked key offered", len(signers), skipped)
	}
	if n := len(p.challenges()); n != 0 {
		t.Fatalf("asked %d times before anything had to be signed, want none", n)
	}

	sig, err := signers[0].Sign(rand.Reader, []byte("data"))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := signers[0].PublicKey().Verify([]byte("data"), sig); err != nil {
		t.Fatalf("signature does not verify: %v", err)
	}
	asked := p.challenges()
	if len(asked) != 1 || !strings.Contains(asked[0].Questions[0].Text, path) || asked[0].Questions[0].Echo || !asked[0].Local {
		t.Fatalf("challenges = %+v, want one masked prompt naming the key", asked)
	}

	// Unlocked once, the key signs again without asking.
	if _, err := signers[0].Sign(rand.Reader, []byte("more")); err != nil {
		t.Fatalf("second Sign: %v", err)
	}
	if n := len(p.challenges()); n != 1 {
		t.Fatalf("asked %d times over two signatures, want once", n)
	}
}

func TestLockedKeyRetriesWrongPassphrase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked_key")
	writeKey(t, path, "hunter2")

	var n int
	p := &recordingPrompter{answer: func(Challenge) ([]string, error) {
		n++
		if n == 1 {
			return []string{"wrong"}, nil
		}
		return []string{"hunter2"}, nil
	}}
	signers, _ := keySigners(ks(path), p)
	if _, err := signers[0].Sign(rand.Reader, []byte("data")); err != nil {
		t.Fatalf("Sign after a wrong then a right passphrase: %v", err)
	}
	if n != 2 {
		t.Fatalf("asked %d times, want 2", n)
	}
}

func TestLockedKeyGivesUpAfterRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked_key")
	writeKey(t, path, "hunter2")

	p := &recordingPrompter{answers: []string{"wrong"}}
	signers, _ := keySigners(ks(path), p)
	_, err := signers[0].Sign(rand.Reader, []byte("data"))
	if err == nil || !strings.Contains(err.Error(), "wrong passphrase") {
		t.Fatalf("err = %v, want a wrong-passphrase error", err)
	}
	if n := len(p.challenges()); n != authRetries {
		t.Fatalf("asked %d times, want %d", n, authRetries)
	}
}

func TestLockedKeyCancelIsReturned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked_key")
	writeKey(t, path, "hunter2")

	signers, _ := keySigners(ks(path), &recordingPrompter{err: ErrAuthCanceled})
	if _, err := signers[0].Sign(rand.Reader, []byte("data")); !errors.Is(err, ErrAuthCanceled) {
		t.Fatalf("err = %v, want ErrAuthCanceled", err)
	}
}

// Keys that need no prompt go first, so a server that takes one never triggers a passphrase prompt.
func TestKeySignersPutsLockedKeysLast(t *testing.T) {
	home := fakeHome(t)
	writeKey(t, filepath.Join(home, ".ssh", "id_ed25519"), "hunter2")
	writeKey(t, filepath.Join(home, ".ssh", "id_rsa"), "")

	signers, _ := keySigners(ks(""), &recordingPrompter{})
	if len(signers) != 2 {
		t.Fatalf("len(signers) = %d, want 2", len(signers))
	}
	if _, ok := signers[0].(*lockedKey); ok {
		t.Fatal("the locked key comes first")
	}
	if _, ok := signers[1].(*lockedKey); !ok {
		t.Fatal("the locked key is not last")
	}
}

func TestKeyPathsStripsQuotes(t *testing.T) {
	paths, explicit := keyPaths(ks(`"C:\Users\me\.ssh\my key"`))
	if !explicit || len(paths) != 1 || paths[0] != `C:\Users\me\.ssh\my key` {
		t.Fatalf("paths = %q, want the unquoted path", paths)
	}
}

// ---- the hint on a failed authentication ----

func TestAuthHintNamesMissingAgentAndKeys(t *testing.T) {
	h := authHint(errors.New("sshx: cannot reach OpenSSH agent"), 0, 0, nil)
	if !strings.Contains(h, "cannot reach OpenSSH agent") || !strings.Contains(h, "IdentityFile") {
		t.Fatalf("hint = %q, want the agent's reason and how to name a key", h)
	}
}

func TestAuthHintNamesSkippedKeys(t *testing.T) {
	h := authHint(nil, 2, 0, []string{"/k (no such file)"})
	if !strings.Contains(h, "/k (no such file)") {
		t.Fatalf("hint = %q, want the skipped key", h)
	}
	if strings.Contains(h, "agent") {
		t.Fatalf("hint = %q mentions the agent, which had keys", h)
	}
}

func TestAuthHintEmptyWhenKeysWereOffered(t *testing.T) {
	if h := authHint(errors.New("no agent"), 0, 1, nil); h != "" {
		t.Fatalf("hint = %q, want none: a key was offered and refused", h)
	}
}

func TestWithAuthHint(t *testing.T) {
	authErr := errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none], no supported methods remain")
	if got := withAuthHint(authErr, "skipped keys: x"); !strings.Contains(got.Error(), "skipped keys: x") || !errors.Is(got, authErr) {
		t.Fatalf("got %v, want the hint appended and the cause kept", got)
	}
	// A bastion's hinted failure passing through the target's dial keeps only the bastion's hint.
	once := withAuthHint(fmt.Errorf("jump: %w", withAuthHint(authErr, "bastion hint")), "target hint")
	if msg := once.Error(); !strings.Contains(msg, "bastion hint") || strings.Contains(msg, "target hint") {
		t.Fatalf("got %q, want the bastion's hint alone", msg)
	}
	other := errors.New("dial tcp: connection refused")
	if got := withAuthHint(other, "skipped keys: x"); got != other {
		t.Fatalf("a non-auth error was changed: %v", got)
	}
}

// ks is the IdentityFile list for one line; "" means none set.
func ks(f string) []string { return []string{f} }

// ---- several IdentityFile lines ----

func TestKeySignersTriesEveryIdentityFile(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "gone")
	work := filepath.Join(dir, "work")
	personal := filepath.Join(dir, "personal")
	writeKey(t, work, "")
	writeKey(t, personal, "")

	signers, skipped := keySigners([]string{missing, work, personal, work}, nil)
	if len(signers) != 2 {
		t.Fatalf("len(signers) = %d, want work and personal once each", len(signers))
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], missing) {
		t.Fatalf("skipped = %v, want the missing file named", skipped)
	}
}

// Explicit files replace the defaults, as in ssh; "IdentityFile none" means no file at all.
func TestKeyPathsExplicitAndNone(t *testing.T) {
	home := fakeHome(t)
	writeKey(t, filepath.Join(home, ".ssh", "id_ed25519"), "")

	if paths, explicit := keyPaths([]string{"~/.ssh/only"}); !explicit || len(paths) != 1 {
		t.Fatalf("paths = %v, want the named file alone", paths)
	}
	if paths, explicit := keyPaths([]string{"none"}); explicit || len(paths) != len(defaultKeyNames) {
		t.Fatalf("paths = %v explicit=%v, want the defaults for IdentityFile none", paths, explicit)
	}
}

func TestIdentityFilesExpandTokens(t *testing.T) {
	home := fakeHome(t)
	h := store.Host{
		Alias: "web", HostName: "web.example.com", Port: 2222,
		IdentityFile:       "%d/.ssh/%r@%h",
		ExtraIdentityFiles: []string{"~/.ssh/%n_%p", "~/.ssh/100%%", "~/.ssh/%z"},
	}
	got := identityFiles(h, "deploy")
	want := []string{
		home + "/.ssh/deploy@web.example.com",
		"~/.ssh/web_2222",
		"~/.ssh/100%",
		"~/.ssh/%z",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("identityFiles = %q, want %q", got, want)
	}
}
