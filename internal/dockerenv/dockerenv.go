// Package dockerenv brings up the throwaway Docker servers hop's end-to-end tests need.
package dockerenv

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// EnvVar is the environment variable that opts a test run into using Docker.
const EnvVar = "HOP_DOCKER_E2E"

// The TOTP secret is fixed so a test can compute codes, hence the loopback-only container.
const (
	User     = "deploy"
	Password = "hunter2"
	Secret   = "ZVUV2W2ZPPJXPKMKV4L2UAFPQY"
	// KeyPassphrase encrypts the locked client keys.
	KeyPassphrase = "correct horse"
)

const image = "hop-twofactor:test"

// container is named per process: `go test ./...` runs each package in its own process.
var container = fmt.Sprintf("hop-twofactor-e2e-%d", os.Getpid())

// TwoFactor is a running two-factor SSH server, one port per shape of login.
type TwoFactor struct {
	// CodePort wants a verification code and nothing else.
	CodePort int
	// KeyPort wants a public key and then a code.
	KeyPort int
	// PasswordPort wants the account password and then a code, as two prompts.
	PasswordPort int
	// EitherPort offers both as alternatives; its password method is offered but never succeeds.
	EitherPort int
	// KeyOnlyPort wants a public key and nothing else, the usual hardened server.
	KeyOnlyPort int
	// ClientKey is the private key KeyPort's and KeyOnlyPort's account authorizes.
	ClientKey string
	// LockedKey and LockedRSAKey are authorized too, encrypted with KeyPassphrase.
	LockedKey    string
	LockedRSAKey string

	keyDir string
}

// Enabled reports whether the environment has opted into Docker-backed tests.
func Enabled() bool { return os.Getenv(EnvVar) != "" }

// StartTwoFactor builds the image and starts the container on ephemeral loopback ports.
func StartTwoFactor() (*TwoFactor, error) {
	dir, err := buildDir("twofactor")
	if err != nil {
		return nil, err
	}

	keyDir, err := os.MkdirTemp("", "hop-2fa-keys")
	if err != nil {
		return nil, fmt.Errorf("dockerenv: key dir: %w", err)
	}
	s := &TwoFactor{
		keyDir:       keyDir,
		ClientKey:    filepath.Join(keyDir, "id_ed25519"),
		LockedKey:    filepath.Join(keyDir, "id_ed25519_locked"),
		LockedRSAKey: filepath.Join(keyDir, "id_rsa_locked"),
	}

	for _, k := range []struct{ typ, path, pass string }{
		{"ed25519", s.ClientKey, ""},
		{"ed25519", s.LockedKey, KeyPassphrase},
		{"rsa", s.LockedRSAKey, KeyPassphrase},
	} {
		if out, err := exec.Command("ssh-keygen", "-t", k.typ, "-N", k.pass, "-q",
			"-f", k.path, "-C", "hop-2fa-test").CombinedOutput(); err != nil {
			s.Stop()
			return nil, fmt.Errorf("dockerenv: ssh-keygen: %v: %s", err, tail(out))
		}
	}

	if out, err := exec.Command("docker", "build", "-t", image, dir).CombinedOutput(); err != nil {
		s.Stop()
		return nil, fmt.Errorf("dockerenv: docker build: %v: %s", err, tail(out))
	}

	// An interrupted run may have left one holding the name.
	exec.Command("docker", "rm", "-f", container).Run()

	if out, err := exec.Command("docker", "run", "-d", "--name", container,
		"-p", "127.0.0.1:0:2222",
		"-p", "127.0.0.1:0:2223",
		"-p", "127.0.0.1:0:2224",
		"-p", "127.0.0.1:0:2225",
		"-p", "127.0.0.1:0:2226",
		"-v", keyDir+":/keys:ro",
		image).CombinedOutput(); err != nil {
		s.Stop()
		return nil, fmt.Errorf("dockerenv: docker run: %v: %s", err, tail(out))
	}

	for _, m := range []struct {
		inside int
		out    *int
	}{{2222, &s.CodePort}, {2223, &s.KeyPort}, {2224, &s.PasswordPort}, {2225, &s.EitherPort}, {2226, &s.KeyOnlyPort}} {
		p, err := publishedPort(container, m.inside)
		if err != nil {
			s.Stop()
			return nil, err
		}
		*m.out = p
	}

	if err := waitForSSH(container, s.CodePort, s.KeyPort, s.PasswordPort, s.EitherPort, s.KeyOnlyPort); err != nil {
		s.Stop()
		return nil, err
	}
	return s, nil
}

// Stop removes the container and the generated key, safe on a half-started server.
func (s *TwoFactor) Stop() {
	exec.Command("docker", "rm", "-f", container).Run()
	if s != nil && s.keyDir != "" {
		os.RemoveAll(s.keyDir)
	}
}

// Logs returns what the container has printed.
func (s *TwoFactor) Logs() string {
	out, _ := exec.Command("docker", "logs", container).CombinedOutput()
	return string(out)
}

// buildDir locates testdata/<name> relative to this source file.
func buildDir(name string) (string, error) {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("dockerenv: cannot locate the package source")
	}
	dir := filepath.Join(filepath.Dir(self), "testdata", name)
	if _, err := os.Stat(filepath.Join(dir, "Dockerfile")); err != nil {
		return "", fmt.Errorf("dockerenv: %w", err)
	}
	return dir, nil
}

// publishedPort asks Docker which loopback port a container port landed on.
func publishedPort(container string, inside int) (int, error) {
	out, err := exec.Command("docker", "port", container, strconv.Itoa(inside)).Output()
	if err != nil {
		return 0, fmt.Errorf("dockerenv: docker port %d: %w", inside, err)
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	_, portStr, err := net.SplitHostPort(line)
	if err != nil {
		return 0, fmt.Errorf("dockerenv: parse %q: %w", line, err)
	}
	return strconv.Atoi(portStr)
}

// waitForSSH waits for a banner, not a TCP connect: Docker's port proxy accepts connections into an empty container.
func waitForSSH(container string, ports ...int) error {
	deadline := time.Now().Add(90 * time.Second)
	for _, p := range ports {
		for {
			if err := banner(p); err == nil {
				break
			}
			if time.Now().After(deadline) {
				logs, _ := exec.Command("docker", "logs", container).CombinedOutput()
				return fmt.Errorf("dockerenv: sshd on %d never sent a banner: %s", p, tail(logs))
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	return nil
}

// banner reads the version string a live sshd sends on connect.
func banner(port int) error {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()

	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 8)
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != "SSH-2.0-" {
		return fmt.Errorf("port %d answered %q, not an SSH banner", port, buf)
	}
	return nil
}

func tail(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	return strings.Join(lines, "\n")
}
