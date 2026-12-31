# Rinse

Rinse frees disk space on a Mac and lets you change your mind. It needs macOS 13 or later and runs on Apple silicon and Intel.

Rinse has not been run on a real Mac yet. The scanning, removal and undo code is tested on Linux; the Mac window, permission prompts, startup controls and most health readings are not.

## Install

1. Run `./build.sh` (see Build below), then drag `dist/Rinse.app` to Applications.
2. Open it. macOS will block it, because it is not signed with a paid Apple developer account.
3. Go to System Settings, Privacy & Security, scroll down and click Open Anyway.
4. Optional: in Privacy & Security, turn on Full Disk Access for Rinse so it can see the Trash and other protected folders.

## What it does

- **Clean up**: app and browser caches, logs, developer files, old installers, device backups and the Trash. Each group says what it holds. Only files that rebuild themselves are ticked, and never those of an app that is open.
- **Files**: a disk map, large files, exact duplicates, and packages left in old projects.
- **Apps**: uninstall with leftovers, and find leftovers of apps already gone.
- **Startup items**: see who made each background program and turn it off.
- **Health**: disk, memory, battery, and what is using memory.
- **Recently removed**: removed items wait seven days and can be put back.

`Rinse.app/Contents/MacOS/Rinse -report` prints the clean-up list in Terminal and changes nothing. `-browser` opens the interface in your browser instead of a window.

## Safety rules

- The interface can only name items that a scan listed, never a path.
- Every removal passes `guard` in `engine/remove.go`. It refuses keychains, mail, messages, iCloud Drive, photo and music libraries, SSH keys, top-level folders, and anything reached through a link.
- An item replaced since the scan is refused.
- The last copy in a set of duplicates is refused.
- Rinse makes no internet connections. Its interface is served on this Mac only, behind a key that changes at each launch.

## Not included

- Malware scanning. That needs a maintained signature database. Rinse does point out unsigned and broken startup items.
- App updates, and cleaning of system files that need an administrator password.

## Build

`./build.sh` writes `dist/Rinse.app` and `dist/Rinse.zip`. `go test ./...` runs the tests. Set `SIGN_IDENTITY` to sign with your own Developer ID.

## License

MIT. See [LICENSE](LICENSE).
