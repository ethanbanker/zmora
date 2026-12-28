Development copies of Duet's onboarding hand-in. None of this is built into Zmora:
`mock.js` is a stand-in daemon, `preview-theme.css` its colours, `check.py` Duet's
checker and `tests/walk.mjs` its browser walk against the stand-in. `FROM-DUET.sha256`
records the files as handed in. The page itself is in internal/daemon/web/ui/onboarding;
docs/ONBOARDING.md says how its calls map onto the daemon.

Changed after hand-in: tests/walk.mjs and check.py use /home/you, the made-up home the publish check allows, instead of the made-up name Duet used. check.py reads the page where it ships and allows its two changes (Zmora's theme script; no stand-in in the shipped page); `go test ./scripts` runs it.
