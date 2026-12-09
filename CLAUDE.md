# General

- At the end of implementation tick the TODO.md checklist items that have been completed.
- Write tests for any new functionality added, and update existing tests if necessary.

# Layout

- `pkg/` is the reusable core, imported by hop's TUI and by the desktop app hui. Keep its exported API stable and tested.
  - `pkg/sshx`: SSH engine, auth, proxies, tunnels
  - `pkg/store`: hosts in `~/.ssh/hop.config`
  - `pkg/config`
  - `pkg/sftpx`
  - `pkg/pathx`
- `internal/` is the TUI and everything only hop uses.
