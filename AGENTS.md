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

# Changes for hui

hui (`../hui`) builds against this checkout through its local, uncommitted `go.work`, so a
change in `pkg/` shows up in hui without a release.

- Commit a `pkg/` change here on its own, with a changelog entry (`stamp note`) that describes it
  in hop's terms, not hui's.
- If the TUI can use the new `pkg/` feature too, wire it up here as well; `pkg/` should not grow
  API that only hui calls without a reason.
- hui's CI builds without `go.work`, against the hop version pinned in hui's `go.mod`. Push hop
  before hui so hui can pin `@main` as a pseudo-version; release hop before hui is released.
