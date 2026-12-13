package sshx

import (
	"errors"
	"strings"
	"testing"

	"github.com/p-arndt/hop/internal/dockerenv"
)

// A publickey-only server with no ssh-agent running: what a fresh Windows box looks like, where the
// OpenSSH agent service is disabled. Everything has to come from the IdentityFile.
// Opt-in: HOP_DOCKER_E2E=1 go test ./pkg/sshx/ -run KeyOnly -v

// passphrasePrompter answers a passphrase prompt and fails any other question.
func passphrasePrompter(t *testing.T) *recordingPrompter {
	p := &recordingPrompter{}
	p.answer = func(c Challenge) ([]string, error) {
		if len(c.Questions) == 1 && strings.Contains(c.Questions[0].Text, "Passphrase") {
			return []string{dockerenv.KeyPassphrase}, nil
		}
		t.Errorf("unexpected challenge %+v", c)
		return nil, ErrAuthCanceled
	}
	return p
}

func TestKeyOnlyPlainKeyWithoutAgent(t *testing.T) {
	requireDocker(t)
	p := passphrasePrompter(t)

	// trust() expects the recording dial to fail, but a key with no passphrase needs no answer,
	// so this dial records the host key and logs in at once.
	fakeHome(t)
	disableAgent(t)
	h := hostAt(server.KeyOnlyPort, server.ClientKey)
	_, err := Connect(h, p)
	var unknown *UnknownHostKeyError
	if !errors.As(err, &unknown) {
		t.Fatalf("first contact err = %v, want *UnknownHostKeyError", err)
	}
	cli, err := ConnectTrusting(h, unknown.Fingerprint, p)
	if err != nil {
		t.Fatalf("ConnectTrusting: %v", err)
	}
	defer cli.Close()

	if got := run(t, cli, "id -un"); !strings.Contains(got, dockerenv.User) {
		t.Fatalf("`id -un` printed %q, want the logged-in user", got)
	}
	if n := len(p.challenges()); n != 0 {
		t.Fatalf("asked %d times for a key with no passphrase", n)
	}
}

func TestKeyOnlyLockedKeysWithoutAgent(t *testing.T) {
	requireDocker(t)
	for name, key := range map[string]string{"ed25519": server.LockedKey, "rsa": server.LockedRSAKey} {
		t.Run(name, func(t *testing.T) {
			requireDocker(t)
			p := passphrasePrompter(t)

			cli := trustAndConnect(t, hostAt(server.KeyOnlyPort, key), p)
			defer cli.Close()

			if got := run(t, cli, "id -un"); !strings.Contains(got, dockerenv.User) {
				t.Fatalf("`id -un` printed %q, want the logged-in user", got)
			}
			asked := p.challenges()
			if len(asked) != 1 {
				t.Fatalf("asked %d times, want one passphrase prompt", len(asked))
			}
			if c := asked[0]; c.Host == "" || c.User != dockerenv.User || c.Questions[0].Echo {
				t.Fatalf("challenge = %+v, want a masked prompt naming the hop", c)
			}
		})
	}
}

func TestKeyOnlyLockedKeyCancelAborts(t *testing.T) {
	requireDocker(t)
	h := hostAt(server.KeyOnlyPort, server.LockedKey)
	trust(t, h)

	cli, err := Connect(h, &recordingPrompter{err: ErrAuthCanceled})
	if err == nil {
		cli.Close()
		t.Fatal("connected after the passphrase prompt was canceled")
	}
	if !errors.Is(err, ErrAuthCanceled) {
		t.Fatalf("err = %v, want ErrAuthCanceled", err)
	}
}

// The report that started this: no agent, the key unusable, and the server wanting a key.
// The error has to say why no key was offered instead of a bare "attempted methods [none]".
func TestKeyOnlyMissingKeyExplainsItself(t *testing.T) {
	requireDocker(t)
	missing := server.ClientKey + "_absent"
	h := hostAt(server.KeyOnlyPort, missing)
	trust(t, h)

	cli, err := Connect(h, passphrasePrompter(t))
	if err == nil {
		cli.Close()
		t.Fatal("connected with no key")
	}
	msg := err.Error()
	if !strings.Contains(msg, "unable to authenticate") || !strings.Contains(msg, missing) || !strings.Contains(msg, "ssh-agent") {
		t.Fatalf("err = %q, want the auth failure explained: the agent and the missing key", msg)
	}
	t.Logf("error shown to the user: %s", msg)
}

// Several IdentityFile lines, the first one stale: ssh moves on, and so must hop.
func TestKeyOnlyLaterIdentityFileWins(t *testing.T) {
	requireDocker(t)
	p := passphrasePrompter(t)

	h := hostAt(server.KeyOnlyPort, server.ClientKey+"_absent")
	h.ExtraIdentityFiles = []string{server.LockedKey}

	cli := trustAndConnect(t, h, p)
	defer cli.Close()

	if got := run(t, cli, "id -un"); !strings.Contains(got, dockerenv.User) {
		t.Fatalf("`id -un` printed %q, want the logged-in user", got)
	}
	if n := len(p.challenges()); n != 1 {
		t.Fatalf("asked %d times, want one passphrase prompt", n)
	}
}
