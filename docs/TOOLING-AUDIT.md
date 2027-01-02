# Tooling audit, Dec 30, 2026

Live log (v0.2.45, 774 tool calls): shell 445 (57%), helpers 108 of
128 shell, curl in 26 shell commands, `python3 -c` 26, grep 22,
unknown-tool refusals 10, missing-input refusals 31. The model often
did not know a dedicated tool existed, or none did.

## Gaps found, ranked

1. **No file tools.** No read/list/search/edit/write; everything was
   shell cat/grep/ls/sed. Fixed read side: `file_read`, `file_list`,
   `file_search` (workspace-relative, Hide/Private respected).
   Write/edit fixed next (v0.2.47): `file_write`/`file_edit` joined
   the scope/copy/merge machinery — sandboxed writes only in scope
   (not busy files, not the git guard), own-copy writes land with the
   copy, trusted writes are immediate, links on the path refused,
   atomic rename, exact-match edit with ambiguity refusal, diff
   summary in the result.
2. **No web search.** `web_get` needs a known address; finding pages
   meant shell-scraping or claiming inability. Fixed: `web_search`
   (DuckDuckGo HTML, Bing fallback when challenged).
3. **No discovery.** Nothing told the model what it held or how to
   get what was missing. Fixed: `tool_catalogue` plus prompt line;
   unknown-tool refusals now name close tools.
4. **Weather** needed search/scrape. Fixed: `weather` (Open-Meteo).
5. **Accounts** (email, calendar, contacts, maps, finance, shopping,
   travel, news): connector machinery exists, nothing connected by
   default; catalogue now routes there explicitly. Needs the person
   to connect accounts / keys.
6. **Media/office**: fixed Jan 2, 2027, local and keyless —
   `document_make` (.docx/.xlsx/.pptx/.pdf in the binary),
   `document_read` (PDF/office text, picture OCR via tesseract),
   `image_edit` (resize/crop/convert), `transcribe` (whisper.cpp +
   a model on the machine, named plainly where missing), `speak`
   (piper voice or espeak-ng, which the installer now puts there),
   plus browser dictation/read-aloud in chat. Image generation
   remains unbuilt: no local model, no smuggled service.
7. **Code execution** is shell (sandboxed or trusted); git is shell;
   database is shell. Adequate for trusted owner, thin for helpers.
8. **Translation, QR, unit/currency**: model knowledge covers most;
   currency rates need web_search. Low value as tools.

## Awareness fixes

- Prompt: one line naming web_search/weather/file tools/catalogue.
- Descriptions: when-to-use first sentence (native list carries full
  text, prose one line; CLI first sentence plus fields).
- Trivial helpers keep file tools, trim catalogue/weather/web_search.
- Prompt ceilings raised by the remainder, recorded in tests.
