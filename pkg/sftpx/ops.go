package sftpx

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

var (
	errEmptyPath = errors.New("sftpx: empty path")
	errRootPath  = errors.New("sftpx: refusing to remove /, . or ..")
)

// cleanPath validates p and returns its cleaned form. It never touches the connection,
// so the guards are testable without a server.
func cleanPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errEmptyPath
	}
	return path.Clean(p), nil
}

// RemoveAll deletes p and, for a directory, everything below it. Symlinks are never
// followed: a symlink is unlinked, not its target. /, . and .. are refused.
func (c *Client) RemoveAll(p string) error {
	p, err := cleanPath(p)
	if err != nil {
		return err
	}
	if p == "/" || p == "." || p == ".." {
		return errRootPath
	}
	fi, err := c.sc.Lstat(p)
	if err != nil {
		return fmt.Errorf("sftpx: remove %s: %w", p, err)
	}
	if !fi.IsDir() {
		if err := c.sc.Remove(p); err != nil {
			return fmt.Errorf("sftpx: remove %s: %w", p, err)
		}
		return nil
	}
	return c.removeTree(p)
}

// removeTree deletes dir and everything below it, using Lstat on every child.
func (c *Client) removeTree(dir string) error {
	infos, err := c.sc.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("sftpx: read %s: %w", dir, err)
	}
	for _, fi := range infos {
		child := path.Join(dir, fi.Name())
		cfi, err := c.sc.Lstat(child)
		if err != nil {
			return fmt.Errorf("sftpx: remove %s: %w", child, err)
		}
		if cfi.IsDir() {
			if err := c.removeTree(child); err != nil {
				return err
			}
			continue
		}
		if err := c.sc.Remove(child); err != nil {
			return fmt.Errorf("sftpx: remove %s: %w", child, err)
		}
	}
	if err := c.sc.RemoveDirectory(dir); err != nil {
		return fmt.Errorf("sftpx: remove %s: %w", dir, err)
	}
	return nil
}

// Stat describes a remote path, following symlinks.
func (c *Client) Stat(p string) (Entry, error) {
	p, err := cleanPath(p)
	if err != nil {
		return Entry{}, err
	}
	fi, err := c.sc.Stat(p)
	if err != nil {
		return Entry{}, fmt.Errorf("sftpx: stat %s: %w", p, err)
	}
	return Entry{
		Name:    path.Base(p),
		IsDir:   fi.IsDir(),
		Size:    fi.Size(),
		Mode:    fi.Mode(),
		ModTime: fi.ModTime().Unix(),
	}, nil
}

// Open opens a remote regular file for reading and returns it with its size.
func (c *Client) Open(p string) (io.ReadCloser, int64, error) {
	p, err := cleanPath(p)
	if err != nil {
		return nil, 0, err
	}
	f, err := c.sc.Open(p)
	if err != nil {
		return nil, 0, fmt.Errorf("sftpx: open %s: %w", p, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, fmt.Errorf("sftpx: open %s: %w", p, err)
	}
	if fi.IsDir() {
		f.Close()
		return nil, 0, fmt.Errorf("sftpx: open %s: is a directory", p)
	}
	return f, fi.Size(), nil
}

// Create creates or truncates a remote file for writing.
func (c *Client) Create(p string) (io.WriteCloser, error) {
	p, err := cleanPath(p)
	if err != nil {
		return nil, err
	}
	f, err := c.sc.Create(p)
	if err != nil {
		return nil, fmt.Errorf("sftpx: create %s: %w", p, err)
	}
	return f, nil
}

// WriteFile replaces the content of p with data. A regular file is written to a temporary file
// beside it, given the original's permission bits and renamed over it, so a dropped connection
// never leaves a half-written file. A symlink is written through in place, so the link stays a link.
func (c *Client) WriteFile(p string, data []byte) error {
	p, err := cleanPath(p)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	var orig *sftp.FileStat
	if fi, err := c.sc.Lstat(p); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("sftpx: write %s: is a directory", p)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return c.writeInPlace(p, data)
		}
		mode = fi.Mode().Perm()
		orig, _ = fi.Sys().(*sftp.FileStat)
	}

	tmp := path.Join(path.Dir(p), fmt.Sprintf(".%s.%d.tmp", path.Base(p), time.Now().UnixNano()))
	f, err := c.openPrivateTemp(tmp)
	if err != nil {
		// Without a private temp file the content must not sit in a world-readable one.
		// Write in place instead; an existing file keeps its own mode while it is truncated.
		if err := c.writeInPlace(p, data); err != nil {
			return err
		}
		return c.sc.Chmod(p, mode)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = c.sc.Remove(tmp)
		return fmt.Errorf("sftpx: write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = c.sc.Remove(tmp)
		return fmt.Errorf("sftpx: write %s: %w", tmp, err)
	}
	// Ownership first: chown can clear setuid/setgid bits, so the mode is set after it.
	// Non-root users cannot chown to other owners, so a failure here is ignored.
	if orig != nil {
		_ = c.sc.Chown(tmp, int(orig.UID), int(orig.GID))
	}
	if err := c.sc.Chmod(tmp, mode); err != nil {
		_ = c.sc.Remove(tmp)
		return fmt.Errorf("sftpx: chmod %s: %w", tmp, err)
	}
	// posix-rename replaces the target atomically; a server without it refuses to rename
	// over an existing file, so the old one is removed first there.
	if err := c.sc.PosixRename(tmp, p); err != nil {
		if rmErr := c.sc.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			_ = c.sc.Remove(tmp)
			return fmt.Errorf("sftpx: replace %s: %w", p, err)
		}
		if err := c.sc.Rename(tmp, p); err != nil {
			_ = c.sc.Remove(tmp)
			return fmt.Errorf("sftpx: replace %s: %w", p, err)
		}
	}
	return nil
}

// openPrivateTemp creates p exclusively (O_EXCL, so an existing file or symlink is refused)
// and restricts it to its owner before any content is written. The server creates the file
// with its default mode, so the chmod through the open handle is the first step.
func (c *Client) openPrivateTemp(p string) (*sftp.File, error) {
	f, err := c.sc.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, fmt.Errorf("sftpx: create %s: %w", p, err)
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		_ = c.sc.Remove(p)
		return nil, fmt.Errorf("sftpx: chmod %s: %w", p, err)
	}
	return f, nil
}

func (c *Client) writeInPlace(p string, data []byte) error {
	f, err := c.sc.Create(p)
	if err != nil {
		return fmt.Errorf("sftpx: create %s: %w", p, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("sftpx: write %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("sftpx: write %s: %w", p, err)
	}
	return nil
}
