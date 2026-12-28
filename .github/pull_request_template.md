**What this changes**

**How it is tested**

Name the tests, and say that you saw each new one fail without the change.

- [ ] `gofmt -l .` prints nothing
- [ ] `go vet ./...` passes
- [ ] the tests this change can affect pass
- [ ] new limits are enforced in code, not only in a prompt or in the docs
- [ ] text in the browser is plain English, and values from a person or a model
      pass through `v` or `line`
- [ ] the guide and CHANGELOG.md say what changed for someone who uses it
- [ ] no names, addresses, host names or paths of a real person
