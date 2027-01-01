# Attribution

Design ideas, no copied code:

- **leech** (consolelabs/leech, MIT): save every step before the next, a core
  without I/O, the four-request hand protocol, "a command never runs twice on
  its own".
- **pstack** (poteto, MIT): fail-closed completion, brief schema, playbooks.

If code from either is ever copied, its licence notice goes with it.

Fonts in the binary, both under the SIL Open Font License (`internal/daemon/web/ui/OFL.txt`):
Atkinson Hyperlegible Next and Mono, and Grenze Gotisch, cut down to the Latin letters.

The built-in memory embedding model is **bge-small-en-v1.5** by BAAI
(https://huggingface.co/BAAI/bge-small-en-v1.5), MIT-licensed. It is not
bundled: Zmora fetches it once at run time from that address, pinned to a
revision and sha256, and keeps a quantised copy in the data folder. The
inference code is Zmora's own.
