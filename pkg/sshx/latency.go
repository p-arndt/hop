package sshx

import (
	"errors"
	"time"
)

// roundTripTimeout bounds RoundTrip so a stalled connection cannot hang a caller indefinitely.
const roundTripTimeout = 5 * time.Second

// RoundTrip times one keepalive request to the server. Any reply counts, including a failure
// reply; only a transport error or a timeout is reported as an error.
func (c *Client) RoundTrip() (time.Duration, error) {
	if c == nil || c.ssh == nil {
		return 0, errors.New("sshx: client not initialized")
	}
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return 0, err
		}
		return time.Since(start), nil
	case <-time.After(roundTripTimeout):
		return 0, errors.New("sshx: keepalive round trip timed out")
	}
}
