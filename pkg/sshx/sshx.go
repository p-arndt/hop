// Package sshx implements the pure-Go SSH engine for hop, over golang.org/x/crypto/ssh.
package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skeema/knownhosts"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/p-arndt/hop/pkg/store"
)

// dialTimeout bounds the TCP connect only: the handshake carries interactive auth and must not be clocked.
const dialTimeout = 15 * time.Second

// Session wraps an interactive SSH shell session; Stdout is the merged stdout+stderr stream.
type Session struct {
	Stdin  io.WriteCloser
	Stdout io.Reader

	sess   *ssh.Session
	pipeWr *io.PipeWriter
}

// Resize informs the remote pty of a new window size.
func (se *Session) Resize(cols, rows int) error {
	if se.sess == nil {
		return errors.New("sshx: session not initialized")
	}
	return se.sess.WindowChange(rows, cols)
}

func (se *Session) Close() error {
	var err error
	if se.sess != nil {
		err = se.sess.Close()
	}
	if se.pipeWr != nil {
		se.pipeWr.Close()
	}
	return err
}

func (se *Session) Wait() error {
	if se.sess == nil {
		return errors.New("sshx: session not initialized")
	}
	return se.sess.Wait()
}

// Client wraps an established *ssh.Client.
type Client struct {
	ssh *ssh.Client

	// NewHostKey is the SHA256 fingerprint of a host key recorded on first contact, else "".
	NewHostKey string

	// waitErr is written before lost closes, so it is only safe to read after observing that close.
	lost    chan struct{}
	waitErr error
}

func newClient(cl *ssh.Client) *Client {
	c := &Client{ssh: cl, lost: make(chan struct{})}
	go func() {
		c.waitErr = cl.Wait()
		close(c.lost)
	}()
	go c.keepalive()
	return c
}

// Keepalive parameters mirroring ssh's ServerAliveInterval/ServerAliveCountMax; without them a blackholed connection is never noticed.
const (
	keepaliveInterval = 15 * time.Second
	keepaliveTimeout  = 10 * time.Second
	keepaliveMisses   = 3
)

func (c *Client) keepalive() {
	t := time.NewTicker(keepaliveInterval)
	defer t.Stop()

	misses := 0
	for {
		select {
		case <-c.lost:
			return
		case <-t.C:
		}
		if c.ping() {
			misses = 0
			continue
		}
		if misses++; misses >= keepaliveMisses {
			c.ssh.Close()
			return
		}
	}
}

// ping reports whether the server answered at all; a failure reply counts, since every server replies to an unknown request type.
func (c *Client) ping() bool {
	done := make(chan error, 1)
	go func() {
		_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(keepaliveTimeout):
		return false
	}
}

// Lost is closed when the connection has gone; a zero Client's nil channel blocks forever.
func (c *Client) Lost() <-chan struct{} { return c.lost }

// IsLost reports, without blocking, whether the connection has gone.
func (c *Client) IsLost() bool {
	select {
	case <-c.lost:
		return true
	default:
		return false
	}
}

// LostErr is why the connection went, or nil while it is still up.
func (c *Client) LostErr() error {
	select {
	case <-c.lost:
		return c.waitErr
	default:
		return nil
	}
}

// AgentAuth builds an ssh.AuthMethod backed by the platform's OpenSSH agent.
func AgentAuth() (ssh.AuthMethod, error) {
	conn, err := dialAgent()
	if err != nil {
		return nil, fmt.Errorf("sshx: %w", err)
	}
	ag := agent.NewClient(conn)
	return ssh.PublicKeysCallback(ag.Signers), nil
}

// authMethods merges agent and file signers into a single publickey method: the client tries each method name at most once.
//
// hint says why a key the user expects might not have been offered; it is empty when there is nothing to say,
// and connectTrust appends it to an authentication failure.
func authMethods(h store.Host, p Prompter) (methods []ssh.AuthMethod, hint string, err error) {
	// One wrapper shared by every prompt, so a cancel ends the dial instead of moving on to the next method.
	var sticky Prompter
	if p != nil {
		sticky = &stickyCancel{p: p}
	}

	signers, agentErr := agentSigners()
	fromAgent := len(signers)

	remoteUser := h.User
	if remoteUser == "" {
		remoteUser = currentUsername()
	}
	keys, skipped := keySigners(identityFiles(h, remoteUser), sticky)
	signers = append(signers, keys...)

	if len(signers) > 0 {
		methods = append(methods, ssh.PublicKeys(signers...))
	}
	if sticky != nil {
		methods = append(methods,
			ssh.RetryableAuthMethod(ssh.KeyboardInteractive(keyboardInteractive(sticky)), authRetries),
			ssh.RetryableAuthMethod(ssh.PasswordCallback(passwordCallback(sticky)), authRetries),
		)
	}

	hint = authHint(agentErr, fromAgent, len(keys), skipped)
	if len(methods) == 0 {
		return nil, "", errors.New("sshx: no usable authentication: " + hint)
	}
	return methods, hint, nil
}

// authHint explains a thin key list: why the agent gave nothing and which key files were passed over.
// With keys on offer and none skipped it is empty, since then the server simply refused them.
func authHint(agentErr error, fromAgent, fromFiles int, skipped []string) string {
	if fromAgent+fromFiles > 0 && len(skipped) == 0 {
		return ""
	}
	var parts []string
	if fromAgent == 0 {
		if agentErr != nil {
			parts = append(parts, "no keys from the ssh-agent: "+strings.TrimPrefix(agentErr.Error(), "sshx: "))
		} else {
			parts = append(parts, "the ssh-agent holds no identities")
		}
	}
	if len(skipped) > 0 {
		parts = append(parts, "skipped keys: "+strings.Join(skipped, ", "))
	} else if fromFiles == 0 {
		parts = append(parts, "no private key found in ~/.ssh (set IdentityFile for the host, or run `ssh-add ~/.ssh/id_ed25519`)")
	}
	return strings.Join(parts, "; ")
}

// hintedError is an authentication failure already explained by the hop it happened on.
type hintedError struct {
	err  error
	hint string
}

func (e *hintedError) Error() string { return fmt.Sprintf("%v (%s)", e.err, e.hint) }
func (e *hintedError) Unwrap() error { return e.err }

// withAuthHint appends hint to a failed authentication, the one error it explains. A ProxyJump bastion's
// failure passes up through the target's dial already hinted, and must not get the target's hint as well.
func withAuthHint(err error, hint string) error {
	if err == nil || hint == "" || errors.Is(err, ErrAuthCanceled) {
		return err
	}
	var done *hintedError
	if errors.As(err, &done) || !strings.Contains(err.Error(), "unable to authenticate") {
		return err
	}
	return &hintedError{err: err, hint: hint}
}

// agentSigners returns the agent's identities; the connection stays open because each signer signs over it.
func agentSigners() ([]ssh.Signer, error) {
	conn, err := dialAgent()
	if err != nil {
		return nil, fmt.Errorf("sshx: %w", err)
	}
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("sshx: read agent identities: %w", err)
	}
	return signers, nil
}

// UnknownHostKeyError reports first contact with no approved fingerprint; nothing is written to known_hosts.
type UnknownHostKeyError struct {
	Hostname    string
	Fingerprint string
	KeyType     string
}

func (e *UnknownHostKeyError) Error() string {
	return fmt.Sprintf("sshx: unknown host key for %s: %s %s", e.Hostname, e.KeyType, e.Fingerprint)
}

// SetJumpResolver installs the alias lookup for ProxyJump; without it a jump name is a bare hostname.
func SetJumpResolver(r JumpResolver) { jumpResolver = r }

var jumpResolver JumpResolver

// Connect dials h; an unknown host aborts with an error unwrapping to *UnknownHostKeyError, writing nothing.
func Connect(h store.Host, p Prompter) (*Client, error) {
	return connect(h, "", p)
}

// ConnectTrusting dials h, recording an unknown key that matches fingerprint; a mismatch is refused as a key swap.
func ConnectTrusting(h store.Host, fingerprint string, p Prompter) (*Client, error) {
	return connect(h, fingerprint, p)
}

func connect(h store.Host, trustedFP string, p Prompter) (*Client, error) {
	return connectTrust(h, &dialState{fingerprint: trustedFP}, p, false)
}

const maxJumpDepth = 10

// dialState carries one dial across the hosts it touches; fingerprint is a single approval, spent on the first host it fits.
type dialState struct {
	fingerprint string
	used        bool
	jumps       []string
}

// enterJump records the next bastion, refusing a repeat or a chain past maxJumpDepth.
func (d *dialState) enterJump(addr string) error {
	for _, seen := range d.jumps {
		if seen == addr {
			return fmt.Errorf("sshx: proxy jump loop: %s appears twice in the chain %s", addr, strings.Join(append(d.jumps, addr), " -> "))
		}
	}
	if len(d.jumps) >= maxJumpDepth {
		return fmt.Errorf("sshx: proxy jump chain longer than %d hops: %s", maxJumpDepth, strings.Join(d.jumps, " -> "))
	}
	d.jumps = append(d.jumps, addr)
	return nil
}

// take returns the approved fingerprint once, then reports empty.
func (d *dialState) take() string {
	if d == nil || d.used || d.fingerprint == "" {
		return ""
	}
	d.used = true
	return d.fingerprint
}

// connectTrust dials h; jump marks a ProxyJump bastion, so its challenges say so.
func connectTrust(h store.Host, trust *dialState, p Prompter, jump bool) (*Client, error) {
	username := h.User
	if username == "" {
		username = currentUsername()
	}

	port := h.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(h.HostName, fmt.Sprintf("%d", port))

	// Only this hop's own methods get its identity: p goes on to dialWithProxy unwrapped, so a ProxyJump
	// bastion stamps its own name instead of asking under this hop's.
	auths, hint, err := authMethods(h, identifyHop(p, username, addr, jump))
	if err != nil {
		return nil, err
	}

	db, khPath, err := hostKeyDB()
	if err != nil {
		return nil, err
	}

	var newKey string
	cfg := &ssh.ClientConfig{
		User: username,
		Auth: auths,
		// Ask only for key types already trusted here, or the server may answer with one we have no entry for and it reads as a mismatch.
		HostKeyAlgorithms: db.HostKeyAlgorithms(addr),
		HostKeyCallback:   tofuHostKeyCallback(db, khPath, trust, &newKey),
		Timeout:           dialTimeout,
	}

	cl, err := dialWithProxy(h, addr, username, port, trust, cfg, p)
	if err != nil {
		return nil, withAuthHint(err, hint)
	}
	cl.NewHostKey = newKey
	return cl, nil
}

// dialWithProxy opens the transport by whichever route h describes; a host's own ProxyJump wins over
// ProxyCommand, as in ssh, and a folder's jump host only applies to a host with neither (EffectiveProxyJump).
func dialWithProxy(h store.Host, addr, username string, port int, trust *dialState, cfg *ssh.ClientConfig, p Prompter) (*Client, error) {
	switch {
	case h.EffectiveProxyJump() != "":
		return dialViaJump(h, addr, trust, cfg, p)
	case strings.TrimSpace(h.ProxyCommand) != "":
		conn, err := dialProxyCommand(h.ProxyCommand, h.HostName, port, username, h.Alias)
		if err != nil {
			return nil, err
		}
		return clientOverConn(conn, addr, cfg)
	default:
		return ConnectAddr(addr, cfg)
	}
}

// dialViaJump dials addr over the bastion's transport; the bastion's own host key is verified by its own dial.
func dialViaJump(h store.Host, addr string, trust *dialState, cfg *ssh.ClientConfig, p Prompter) (*Client, error) {
	j, err := parseJump(h.EffectiveProxyJump())
	if err != nil {
		return nil, err
	}

	bh := jumpTarget(j, jumpResolver)
	bastionPort := bh.Port
	if bastionPort == 0 {
		bastionPort = 22
	}
	if err := trust.enterJump(net.JoinHostPort(bh.HostName, strconv.Itoa(bastionPort))); err != nil {
		return nil, err
	}

	bastion, err := connectTrust(bh, trust, p, true)
	if err != nil {
		return nil, fmt.Errorf("sshx: proxy jump via %s: %w", j.Host, err)
	}

	// ClientConfig.Timeout does not reach here — only ssh.Dial reads it.
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	conn, err := bastion.ssh.DialContext(ctx, "tcp", addr)
	if err != nil {
		bastion.Close()
		return nil, fmt.Errorf("sshx: proxy jump %s -> %s: %w", j.Host, addr, err)
	}

	cl, err := clientOverConn(conn, addr, cfg)
	if err != nil {
		bastion.Close()
		return nil, err
	}
	go func() {
		<-cl.Lost()
		bastion.Close()
	}()
	return cl, nil
}

// clientOverConn completes the handshake over an established stream, closing conn on failure.
func clientOverConn(conn net.Conn, addr string, cfg *ssh.ClientConfig) (*Client, error) {
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("sshx: handshake with %s: %w", addr, err)
	}
	return newClient(ssh.NewClient(c, chans, reqs)), nil
}

// ConnectAddr dials addr with the supplied config.
func ConnectAddr(addr string, cfg *ssh.ClientConfig) (*Client, error) {
	cl, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, fmt.Errorf("sshx: dial %s: %w", addr, err)
	}
	return newClient(cl), nil
}

// Shell opens an interactive login shell with a pty of the given size.
func (c *Client) Shell(cols, rows int) (*Session, error) {
	return c.startPTY(cols, rows, func(s *ssh.Session) error { return s.Shell() })
}

// Command runs cmd on a pty of the given size.
func (c *Client) Command(cmd string, cols, rows int) (*Session, error) {
	return c.startPTY(cols, rows, func(s *ssh.Session) error { return s.Start(cmd) })
}

// Output runs cmd without a pty and returns its stdout; stderr is discarded.
func (c *Client) Output(cmd string) (string, error) {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return "", fmt.Errorf("sshx: new session: %w", err)
	}
	defer sess.Close()

	// Closing the session is what unblocks a hung read, so the timer closes it.
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTimer(outputTimeout)
		defer t.Stop()
		select {
		case <-done:
		case <-t.C:
			sess.Close()
		}
	}()

	out, err := sess.Output(cmd)
	if err != nil {
		return "", fmt.Errorf("sshx: run %q: %w", cmd, err)
	}
	return string(out), nil
}

const outputTimeout = 10 * time.Second

// startPTY opens a session with a pty and hands it to start, with stdout and stderr merged.
func (c *Client) startPTY(cols, rows int, start func(*ssh.Session) error) (*Session, error) {
	sess, err := c.ssh.NewSession()
	if err != nil {
		return nil, fmt.Errorf("sshx: new session: %w", err)
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		return nil, fmt.Errorf("sshx: request pty: %w", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, fmt.Errorf("sshx: stdin pipe: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, fmt.Errorf("sshx: stdout pipe: %w", err)
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		sess.Close()
		return nil, fmt.Errorf("sshx: stderr pipe: %w", err)
	}

	// Merge stdout and stderr into one ordered stream.
	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		io.Copy(pw, stdout)
	}()
	go func() {
		defer wg.Done()
		io.Copy(pw, stderr)
	}()
	// Close the write end once both copiers finish, so readers see EOF.
	go func() {
		wg.Wait()
		pw.Close()
	}()

	if err := start(sess); err != nil {
		sess.Close()
		pw.Close()
		return nil, fmt.Errorf("sshx: start: %w", err)
	}

	return &Session{
		Stdin:  stdin,
		Stdout: pr,
		sess:   sess,
		pipeWr: pw,
	}, nil
}

// SSHClient returns the underlying *ssh.Client.
func (c *Client) SSHClient() *ssh.Client { return c.ssh }

func (c *Client) Close() error {
	if c.ssh == nil {
		return nil
	}
	return c.ssh.Close()
}

// currentUsername returns the current OS user, stripping any Windows DOMAIN\ prefix.
func currentUsername() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	name := u.Username
	if i := strings.LastIndex(name, `\`); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// hostKeyDB opens ~/.ssh/known_hosts, creating the file and its directory on first run.
func hostKeyDB() (*knownhosts.HostKeyDB, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", fmt.Errorf("sshx: locate home dir: %w", err)
	}
	sshDir := filepath.Join(home, ".ssh")
	khPath := filepath.Join(sshDir, "known_hosts")

	// knownhosts.NewDB needs both to exist.
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		return nil, "", fmt.Errorf("sshx: create .ssh dir: %w", err)
	}
	if _, err := os.Stat(khPath); errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(khPath, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, "", fmt.Errorf("sshx: create known_hosts: %w", err)
		}
		f.Close()
	}

	db, err := knownhosts.NewDB(khPath)
	if err != nil {
		return nil, "", fmt.Errorf("sshx: load known_hosts: %w", err)
	}
	return db, khPath, nil
}

// tofuHostKeyCallback accepts a known key, rejects a changed one, and records first contact only against an approved fingerprint.
func tofuHostKeyCallback(db *knownhosts.HostKeyDB, khPath string, trust *dialState, recorded *string) ssh.HostKeyCallback {
	inner := db.HostKeyCallback()

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := inner(hostname, remote, key)
		switch {
		case err == nil:
			return nil
		case knownhosts.IsHostKeyChanged(err):
			return fmt.Errorf("sshx: host key mismatch for %s: %w", hostname, err)
		case knownhosts.IsHostUnknown(err):
			fp := ssh.FingerprintSHA256(key)
			trustedFP := trust.take()
			if trustedFP == "" {
				return &UnknownHostKeyError{Hostname: hostname, Fingerprint: fp, KeyType: key.Type()}
			}
			if fp != trustedFP {
				return fmt.Errorf("sshx: host key for %s does not match the approved fingerprint (got %s, expected %s); possible key swap", hostname, fp, trustedFP)
			}
			if aerr := appendKnownHost(khPath, hostname, remote, key); aerr != nil {
				return fmt.Errorf("sshx: record new host key for %s: %w", hostname, aerr)
			}
			*recorded = fp
			return nil
		}
		return err
	}
}

func appendKnownHost(path, hostname string, remote net.Addr, key ssh.PublicKey) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return knownhosts.WriteKnownHost(f, hostname, remote, key)
}
