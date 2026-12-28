# Contributing

Thank you for helping. Small, clear changes are the easiest to take.

## Build

You need Linux, Go 1.27.5 or newer, and a kernel that lets ordinary users make
user namespaces; see [Getting started](docs/guide/getting-started.md).

    make build        # bin/zmora

## Tests

    gofmt -l .        # prints nothing when all is formatted
    go vet ./...
    make test         # go vet, then every test with -race

| Part | Takes |
|---|---|
| `internal/...`, `examples`, `scripts` | seconds; `internal/hand` runs real sandboxes and takes a few |
| `cmd/zmora` | many minutes: it builds the program and runs the real daemon and hand |

While you work, run what your change can touch:

    go test -count=1 ./internal/core/
    go test -count=1 -run TestAWriteOutsideTheScopeIsThrownAway ./cmd/zmora/

`-race` needs a C compiler; the tests in `cmd/zmora` build the program without it
when there is none. `-short` leaves out the slowest ones, which restart the daemon
many times or wait for the clock. Tests that talk to a real model run only when
`ZMORA_LIVE_CONFIG` names a settings file with one.

The end-to-end tests make their folders in `$TMPDIR`. A unix socket path can have
at most 107 characters, so keep that path short.

## Guardrails live in code

A limit that matters is held by code that fails closed: a check before the call,
the kernel, or the record. Never by asking a model, and never only by
documentation. When you add a way for a task to reach something, add the check
that refuses it otherwise, and a test that tries to get past it.

- `internal/core` makes no I/O. A test enforces it.
- Every step is saved before the next one starts. A command never runs twice by
  itself.
- What a person approves is exactly what runs.
- A setting that would turn off something that always needs a yes is refused.
- What a user or a model wrote goes through the template helpers `v` or `line`
  before it is on a page.

## Every behaviour gets a test

Write the test first, and see it fail without your change. End-to-end tests are in
`cmd/zmora` and run the real program against a scripted model, which reads its
answers from the brief. The helpers are in `crash_test.go`, `setup_test.go` and
`roles_test.go`. This one is in `cmd/zmora/guide_test.go`:

    func TestAWriteOutsideTheScopeIsThrownAway(t *testing.T) {
        r := newRig(t)
        r.startDaemon()
        r.waitUp()
        sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo x > outside; echo y > ran")}, finish("ran")}})
        sp.Scope, sp.Output = []string{"ran"}, "ran"
        id, err := r.submit(sp)
        if err != nil {
            t.Fatal(err)
        }
        r.until(15*time.Second, "done", func() bool { return r.task(id).State == core.StateDone })
        if _, err := os.Stat(r.work + "/outside"); err == nil {
            t.Fatal("a write outside the scope was kept")
        }
        if b, _ := os.ReadFile(r.work + "/ran"); string(b) != "y\n" {
            t.Fatalf("ran holds %q", b)
        }
    }

`newRig` starts a hand in a fresh folder; `startDaemon` adds a daemon with the
scripted model. `brief` turns a script into a brief: each turn is the model's
answer to one step, and the last one repeats.

## Style

- Short, plain sentences, in code comments and on the page. Text in the interface
  is for somebody who is not technical.
- Small functions. A comment says why, where the code cannot.
- No new dependencies.
- Nothing about a particular person or machine in code, tests or examples: use
  addresses from `10.0.0.0/24` or `192.0.2.0/24`, and made-up names.
  `go test ./scripts/` checks this.

## Changes to the record

The record is append-only and everything else is made from it. A new kind of event
needs to fold the same way after a restart, a crash and `zmora rebuild`.

## Licences

Zmora is under the [Apache License 2.0](LICENSE). What you send in comes under the same
licence, as its section 5 says; there is nothing else to sign. Send only what you may
give away, and name the source of anything you did not write yourself.

`THIRD_PARTY_NOTICES` lists the licence of every module linked into the program.
After changing `go.mod`, run `scripts/notices.sh`; a test fails otherwise.
