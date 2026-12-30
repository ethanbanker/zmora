# Releasing

A release is a signed set of files on a GitHub release of `ethanbanker/zmora`
(the name is in `deploy/REPO`). Installed copies take updates only from there, and
only when the signature matches a key they already trust.

## Files of a release

| File | What it is |
|---|---|
| `zmora-linux-amd64`, `zmora-linux-arm64` | the static program; built with `-trimpath` and no build id, so the tag builds to the same bytes again |
| `install.sh` | the one-command installer for exactly this release: repository, version, both checksums, trusted keys and `zmora-ctl` filled in |
| `proxmox-install.sh` | run on a Proxmox VE host: makes a new container and installs this release in it, signature checked first |
| `zmora-ctl` | updates, rollback, status (also inside `install.sh`) |
| `RELEASE` | `version`, `channel`, `commit`, `date`, `repo` |
| `CHANGES.md` | this release's section of `CHANGELOG.md` |
| `SHA256SUMS` | the checksum of every file above and the notices |
| `SHA256SUMS.sig` | Ed25519 signature of `SHA256SUMS`, base64 |
| `LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES` | they go with the program |

## Channels

- **stable**: tags `vX.Y.Z`, published as normal releases. `releases/latest` points at
  the newest one, so checking needs no API.
- **dev**: tags `vX.Y.Z-dev.N`, published as pre-releases. A copy on the dev channel
  takes the newest of both kinds; `v1.2.0-dev.3` is older than `v1.2.0`.

An installed copy never goes to an older version by itself (`--allow-older` or
`zmora-ctl rollback` for that).

## The signing key

`scripts/release-key.sh` makes it in `~/.config/zmora-release/release-key.pem` and
prints the line for `deploy/keys/release-keys.txt`. The private key never goes into
any repository. Keep an offline copy: without it no installed copy can be updated
(they would need the install command again with a new key).

To change keys: add the new key's line, release once signed with the old key (the
installed copies learn the new key from that release's `install.sh`), then remove the
old line in a later release.

## Cutting a release

0. Replay the real log under the new binary before anything is published:
   `scripts/scratch-gate.sh replay BACKUP.tgz ./bin/zmora` with a backup of
   the live instance (or its data folder). It restores into a throwaway
   folder and refolds the whole record; a version whose replay would
   crash-loop the update fails here, on a copy, instead. It does not start
   the daemon on the copy — schedules and notices in a real log would
   really run — so booting stays the update's own check, with rollback.
1. Add a `## vX.Y.Z` section to `CHANGELOG.md` and commit.
2. `scripts/cut.sh vX.Y.Z PUBDIR` writes a copy without the owner's papers
   (`scripts/public.sh` refuses private addresses, personal paths and secrets), commits
   it in the public repository `PUBDIR` with one commit per release and no private
   history, tags it, and builds and signs `PUBDIR/dist/vX.Y.Z`.
3. `scripts/verify-release.sh PUBDIR/dist/vX.Y.Z` (in `PUBDIR`) checks the signature
   and checksums and builds both programs again to compare.
4. With the owner's yes, in `PUBDIR`:
   `ZMORA_PUBLISH_YES=vX.Y.Z scripts/publish-github.sh vX.Y.Z` pushes the commit and
   tag and makes the GitHub release (a pre-release for dev tags). It refuses without
   that exact yes.
5. Where the repository has the `release-check` workflow, it then checks the published
   release from the outside. Pushing workflows needs a token with the `workflow` scope;
   without one, cut with `--no-workflows`.

## Testing without GitHub

`deploy/test/make-releases.sh REPO OUT` builds a set of test releases signed with a
throwaway key: good ones on both channels, one whose program does not start, one
signed by an untrusted key, one changed after signing and one unsigned.
`deploy/test/e2e-update.sh OUT` serves them from a stand-in GitHub
(`deploy/test/fakegithub.py`) and runs install, check, download, both channels,
refusal of every bad release, automatic updates, undoing a broken update, rollback and
a fresh install on the dev channel in a throwaway systemd container.
