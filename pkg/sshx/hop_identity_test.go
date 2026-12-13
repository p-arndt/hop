package sshx

import "testing"

// A ProxyJump dial answers the bastion and the target through the same Prompter; each hop's challenges must say which hop asked.
func TestIdentifyHopStampsJumpAndTarget(t *testing.T) {
	rec := &recordingPrompter{answers: []string{"pw"}}

	bastion := identifyHop(rec, "alice", "bastion.example:2222", true)
	if _, err := passwordCallback(bastion)(); err != nil {
		t.Fatal(err)
	}
	target := identifyHop(rec, "root", "10.0.0.5:22", false)
	if _, err := passwordCallback(target)(); err != nil {
		t.Fatal(err)
	}

	if len(rec.seen) != 2 {
		t.Fatalf("saw %d challenges, want 2", len(rec.seen))
	}
	want := []Challenge{
		{User: "alice", Host: "bastion.example:2222", Jump: true},
		{User: "root", Host: "10.0.0.5:22", Jump: false},
	}
	for i, w := range want {
		got := rec.seen[i]
		if got.User != w.User || got.Host != w.Host || got.Jump != w.Jump {
			t.Errorf("challenge %d: got User=%q Host=%q Jump=%v, want User=%q Host=%q Jump=%v",
				i, got.User, got.Host, got.Jump, w.User, w.Host, w.Jump)
		}
	}
}

// Keyboard-interactive rounds from the server must carry the same hop identity, and the server's own Name must not override it.
func TestIdentifyHopReachesKeyboardInteractive(t *testing.T) {
	rec := &recordingPrompter{answer: func(Challenge) ([]string, error) { return []string{"123456"}, nil }}
	cb := keyboardInteractive(identifyHop(rec, "root", "10.0.0.5:22", false))
	if _, err := cb("Server says: Bastion login", "", []string{"OTP:"}, []bool{true}); err != nil {
		t.Fatal(err)
	}
	c := rec.seen[0]
	if c.User != "root" || c.Host != "10.0.0.5:22" || c.Jump {
		t.Errorf("got User=%q Host=%q Jump=%v", c.User, c.Host, c.Jump)
	}
	if c.Name != "Server says: Bastion login" {
		t.Errorf("wire Name altered: %q", c.Name)
	}
}

// A nil Prompter stays nil, so authMethods still offers keys only.
func TestIdentifyHopKeepsNilPrompterNil(t *testing.T) {
	if identifyHop(nil, "u", "h:22", true) != nil {
		t.Fatal("identifyHop(nil) must return nil")
	}
}

// Regression: a ProxyJump dial once handed the target's wrapped prompter to the bastion, whose challenges
// then reached the UI under the target's name, so a bastion could ask for the target's password.
func TestIdentifyHopDoesNotNest(t *testing.T) {
	rec := &recordingPrompter{answers: []string{"pw"}}
	target := identifyHop(rec, "root", "10.0.0.5:22", false)
	bastion := identifyHop(target, "alice", "bastion.example:2222", true)
	if _, err := passwordCallback(bastion)(); err != nil {
		t.Fatal(err)
	}
	c := rec.seen[0]
	if c.User != "alice" || c.Host != "bastion.example:2222" || !c.Jump {
		t.Fatalf("bastion challenge reached the UI as User=%q Host=%q Jump=%v", c.User, c.Host, c.Jump)
	}
}
