package sshx

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/p-arndt/hop/pkg/pathx"
	"github.com/p-arndt/hop/pkg/store"
)

// defaultKeyNames are the private keys OpenSSH tries when a host names no IdentityFile, in its order.
var defaultKeyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa", "id_dsa"}

// keySigners loads private keys from disk; a missing or unusable key is skipped but named in skipped.
//
// A passphrase-protected key is offered through p and unlocked only once the server says it would accept it,
// as ssh does; with no p, or no public half to offer it by, it is skipped. Locked keys come last, so keys
// that need no prompt are tried first.
func keySigners(identityFiles []string, p Prompter) (signers []ssh.Signer, skipped []string) {
	paths, explicit := keyPaths(identityFiles)

	var locked []ssh.Signer
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			if explicit && !errors.Is(err, os.ErrNotExist) {
				skipped = append(skipped, fmt.Sprintf("%s (%v)", path, err))
			} else if explicit {
				skipped = append(skipped, fmt.Sprintf("%s (no such file)", path))
			}
			continue
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			var pmErr *ssh.PassphraseMissingError
			switch {
			case errors.As(err, &pmErr):
				pub := pmErr.PublicKey
				if pub == nil {
					pub = readPublicHalf(path)
				}
				if p != nil && pub != nil {
					locked = append(locked, &lockedKey{path: path, pem: data, pub: pub, p: p})
				} else {
					skipped = append(skipped, fmt.Sprintf("%s (passphrase-protected; run `ssh-add %s`)", path, path))
				}
			case explicit:
				skipped = append(skipped, fmt.Sprintf("%s (%v)", path, err))
			}
			continue
		}
		signers = append(signers, signer)
	}
	return append(signers, locked...), skipped
}

// readPublicHalf reads path.pub, which a legacy encrypted PEM key needs: it carries no public key in the clear.
func readPublicHalf(path string) ssh.PublicKey {
	data, err := os.ReadFile(path + ".pub")
	if err != nil {
		return nil
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil
	}
	return pub
}

// keyPaths resolves the keys to try; IdentityFiles are explicit, so a typo in one surfaces rather than falling back.
// The ssh_config import already unquotes a path; a host typed into a UI may still carry the quotes.
func keyPaths(identityFiles []string) (paths []string, explicit bool) {
	seen := map[string]bool{}
	for _, f := range identityFiles {
		f = strings.Trim(strings.TrimSpace(f), `"`)
		if f == "" || strings.EqualFold(f, "none") {
			continue
		}
		f = pathx.ExpandHome(f)
		if !seen[f] {
			seen[f] = true
			paths = append(paths, f)
		}
	}
	if len(paths) > 0 {
		return paths, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, false
	}
	for _, name := range defaultKeyNames {
		paths = append(paths, filepath.Join(home, ".ssh", name))
	}
	return paths, false
}

// errNoPassphrase is a passphrase prompt answered with nothing. A signing error ends the whole publickey
// method in x/crypto, so any key after this one goes untried; locked keys come last for that reason.
var errNoPassphrase = errors.New("sshx: no passphrase given")

// lockedKey is a passphrase-protected key that asks for its passphrase the first time it has to sign.
//
// The client signs only after the server has said it would accept the public key, so a host that
// takes another key, or wants none, never prompts for this one.
type lockedKey struct {
	path string
	pem  []byte
	pub  ssh.PublicKey
	p    Prompter

	mu     sync.Mutex
	signer ssh.AlgorithmSigner
}

func (k *lockedKey) PublicKey() ssh.PublicKey { return k.pub }

func (k *lockedKey) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return k.SignWithAlgorithm(rand, data, "")
}

func (k *lockedKey) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	s, err := k.unlock()
	if err != nil {
		return nil, err
	}
	return s.SignWithAlgorithm(rand, data, algorithm)
}

// unlock asks for the passphrase until it decrypts the key, authRetries times at most.
func (k *lockedKey) unlock() (ssh.AlgorithmSigner, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.signer != nil {
		return k.signer, nil
	}

	for range authRetries {
		answers, err := k.p.Ask(Challenge{
			Questions: []Question{{Text: fmt.Sprintf("Passphrase for key %s:", k.path)}},
			Local:     true,
		})
		if err != nil {
			return nil, err
		}
		if len(answers) != 1 {
			return nil, fmt.Errorf("sshx: prompter returned %d answers for the passphrase prompt", len(answers))
		}
		if answers[0] == "" {
			return nil, errNoPassphrase
		}

		signer, err := ssh.ParsePrivateKeyWithPassphrase(k.pem, []byte(answers[0]))
		if errors.Is(err, x509.IncorrectPasswordError) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("sshx: unlock %s: %w", k.path, err)
		}
		as, ok := signer.(ssh.AlgorithmSigner)
		if !ok {
			return nil, fmt.Errorf("sshx: unlock %s: a %s key cannot sign here", k.path, signer.PublicKey().Type())
		}
		k.signer = as
		return as, nil
	}
	return nil, fmt.Errorf("sshx: wrong passphrase for %s", k.path)
}

// identityFiles lists h's IdentityFile lines with ssh's %-tokens expanded, for a login as remoteUser.
func identityFiles(h store.Host, remoteUser string) []string {
	files := make([]string, 0, 1+len(h.ExtraIdentityFiles))
	for _, f := range append([]string{h.IdentityFile}, h.ExtraIdentityFiles...) {
		if strings.TrimSpace(f) != "" {
			files = append(files, expandTokens(f, h, remoteUser))
		}
	}
	return files
}

// expandTokens resolves the %-tokens ssh_config allows in IdentityFile; an unknown token is left as written.
func expandTokens(s string, h store.Host, remoteUser string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case '%':
			b.WriteByte('%')
		case 'd':
			home, _ := os.UserHomeDir()
			b.WriteString(home)
		case 'u':
			b.WriteString(currentUsername())
		case 'r':
			b.WriteString(remoteUser)
		case 'h':
			b.WriteString(h.HostName)
		case 'n':
			b.WriteString(h.Alias)
		case 'p':
			port := h.Port
			if port == 0 {
				port = 22
			}
			b.WriteString(strconv.Itoa(port))
		case 'l':
			host, _ := os.Hostname()
			if i := strings.IndexByte(host, '.'); i >= 0 {
				host = host[:i]
			}
			b.WriteString(host)
		case 'L':
			host, _ := os.Hostname()
			b.WriteString(host)
		default:
			b.WriteByte('%')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
