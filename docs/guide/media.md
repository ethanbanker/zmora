# Documents, pictures and voice

Ask for a deliverable and it is made on this machine, with no key and
nothing sent to a service: "make this a Word document", "put these
numbers in a spreadsheet", "slides from this outline", "a PDF of the
report". The file lands in the work folder and is linked in the
answer, ready to download.

| Ask for | What is made |
|---|---|
| Word (`.docx`) | Headings, lists and tables in Word's own styles, so its navigation pane works |
| Excel (`.xlsx`) | Sheets with a bold, frozen header row and filters; a cell starting `=` is a formula |
| PowerPoint (`.pptx`) | 16:9 slides, each heading a slide |
| PDF | A paged document with page numbers. Letters outside the common European set are spelled plainly; a Word document keeps everything |

Reading works the other way too: a PDF, office file or picture in the
work folder can be read back — a picture's words by OCR where the
machine has `tesseract` (the installer puts it there), a scanned PDF
the same way. Pictures can be resized, cropped square and converted
between PNG, JPEG and GIF.

## Voice

In the chat, **Dictate** writes what you say into the message box and
**Listen** reads the last answer aloud. Both use the browser's own
speech, so they appear only where the browser has it — and in some
browsers recognition is the browser maker's service (Chrome sends the
audio to Google), which the button's label says. Nothing passes
through Zmora.

For a sound file, ask to transcribe it, or to speak a text into a
`.wav`. That runs on this machine:

- **Speaking** uses a piper voice where one is in `models/` in the
  work folder (a `.onnx` voice file), else `espeak-ng`, which the
  installer puts on a fresh machine. Piper sounds like a person;
  espeak-ng sounds like a robot from 1985, but it is always there.
- **Transcribing** needs whisper.cpp (`whisper-cli`) installed and a
  ggml model file in `models/` in the work folder, such as
  `ggml-base.en.bin`. Zmora does not download a model itself, and
  does not send sound anywhere: where either piece is missing, the
  answer says exactly which, and nothing is faked. Other sound
  formats than `.wav` also need `ffmpeg` to convert them.

Whoever runs the machine can point `ZMORA_WHISPER_MODEL` or
`ZMORA_PIPER_VOICE` at a model or voice file instead. A sandboxed
task can reach only the work folder, so a model it must use belongs
there; a trusted task can use one anywhere on the machine.

## What is not here

There is no picture generation: finding real pictures is built in,
making new ones would need a model or a service, and neither is
smuggled in. Video editing is the same — `ffmpeg` in shell, where
installed, is the honest route, and a task can build a plugin around
it for next time.
