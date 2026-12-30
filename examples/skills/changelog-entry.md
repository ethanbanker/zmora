---
name: changelog-entry
version: 1.0.0
kind: skill
description: Writes one changelog entry for a change, in plain words.
status: active
tier: orchestrator
needs: [read, work]
evidence: [entry]
author: you
eval: untested
---
Read the diff first. Write one line for each change a user would notice.
Put the line under Added, Changed or Fixed. Put the line you wrote in the
evidence as "entry".
