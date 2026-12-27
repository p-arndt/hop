# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## 0.18.1 - 2026-12-27

### Added

- hop is now licensed under the MIT License

## 0.18.0 - 2026-12-17

### Added

- A host folder can have its own jump host: hosts in the folder that set no ProxyJump or ProxyCommand of their own go through it, a host opts out with ProxyJump none, and hop.config carries it so plain ssh routes the same way.
- Folders in the sidebar: each folder is a section, in an order you set, with m to move a host into one, shift+n for a new one, and e, x and shift+k/j on a folder heading to rename, delete and reorder it. A new Host order setting keeps the hosts in a folder where you put them (manual) or most-used first (frecency, the default).

## 0.17.0 - 2026-12-15

### Added

- Hosts can be sorted into folders with a manual order: folders are the host group, empty folders are kept, and hosts and folders keep the order you give them. Older hop versions drop that order when they save, so update hop together with hui.
- Hosts can have a startup command, such as `tmux new -A -s main`, that every new shell on them runs after changing into the default directory.

## 0.16.0 - 2026-12-15

### Added

- Hosts can have a description: set it in the host form, and it shows under the host in the sidebar and in its details
- Settings, Descriptions chooses where the sidebar shows them: on a line below the host, after its name, or not at all

## 0.15.0 - 2026-12-13

### Added

- Every IdentityFile line of a host is tried in order, including those from Host *, and tokens like %d, %u, %h and %r in the path are expanded
- Keys protected by a passphrase work without a running ssh-agent: hop asks for the passphrase when the server would accept the key

### Changed

- A failed login with no usable key now says why, for example that the ssh-agent is not running or which key file was skipped

### Fixed

- Behind a ProxyJump, the jump host's prompts really do name the jump host now; 0.14.2 still showed them under the target's name

## 0.14.2 - 2026-12-10

### Fixed

- Behind a ProxyJump, the password or code prompt names the host that is actually asking, so a jump host can no longer pose as the target
- Saving a file over SFTP no longer leaves its content briefly readable by other users on the server: the temp file is private before anything is written, and keeps the original's owner

## 0.14.1 - 2026-12-10

### Changed

- The SSH engine, host store and SFTP client are now importable Go packages under github.com/p-arndt/hop/pkg, which the desktop app hui builds on. The hop command itself is unchanged.

## 0.14.0 - 2026-10-26

### Added

- Remap keyboard shortcuts through config.json.

### Fixed

- Prevent clicks in a terminal from replacing the clipboard with a single character

## 0.13.0 - 2026-09-24

### Added

- Copy out of vim with shift+drag
- Go to anything open on any host with ctrl+o space; every host reopens where you left off
- New ctrl+o keys: space go to, tab last host, ←/→ switch host, f files, j terminal panel, t tree, b sidebar
- Terminal panel under your files, and a preview of the file under the cursor

### Changed

- ctrl+b now reaches the remote (e.g. tmux); hide the sidebar with ctrl+o b
- ctrl+o is the leader everywhere, including the file browser; leave with esc esc
- New layout: one sidebar with your hosts, what's open on them and the file tree. esc esc to jump in, enter to go

### Fixed

- A rebound leader key now works everywhere
- esc esc no longer quits hop
- Previewing a link to a pipe no longer freezes hop

### Security

- Directory names with control characters are never typed into a shell
- Remote file and directory names can't send escape sequences to your terminal
