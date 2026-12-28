# Security

## Reporting a problem

Please do not open a public issue for a security problem. Use *Report a vulnerability*
under the *Security* tab of the repository: only the maintainers see it.

Say what you found, how to see it happen, and which version or commit you used.
You will get an answer within a week. Once a fix is out, you are named in the
changelog if you want to be.

## What counts

Anything that lets a task, a model, a web page it reads, or another person on the
same install do more than the [safety page](docs/guide/safety.md) says it can.
For example:

- a command that writes outside its scope, reads your home folder, or reaches the
  network without a yes;
- something that runs, sends, deletes or spends without the approval it needs, or
  other than what was approved;
- a command that runs twice by itself;
- a brief, skill or setting that turns a guardrail off;
- one person seeing or changing another person's work, keys or memory;
- the web page acting on a request from another site.

What the safety page lists as not protected against, such as a kernel exploit, is
known. Better protection there is still welcome, as an ordinary issue.

## Supported versions

Only the newest release gets fixes.
