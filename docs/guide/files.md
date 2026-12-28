# Files you attach

In a chat, press **Attach** (on a phone, the plus), or drop or paste a file. Then ask about
it. A file can have up to 25 MB, and a conversation up to 20 of them.

| Kind | What is read |
|---|---|
| PDF | Its text. This needs the program `pdftotext`, from the package `poppler-utils` |
| Word, Excel, PowerPoint (`.docx`, `.xlsx`, `.pptx`) and OpenDocument | Text and tables. A sheet comes with row and column names, and says which sheets are hidden |
| Text, CSV, code | As it is; old Windows and UTF-16 letters are converted |
| Pictures (PNG, JPEG, GIF) and scanned PDFs | The words in them, not what they show. Up to 20 pages of a scan. Letters and numbers can come out wrong, and the model is told so. This needs `tesseract`, from the package `tesseract-ocr`, and reads the languages installed for it |
| `.doc`, `.xls`, HEIC and WebP pictures, files with a password | Kept, but not read. The page says so when you attach one |

What the file is, is told from what is in it, never from its name. Of very long documents
the first 4 MB of text are read.

What follows in the same conversation has the files too. To have the original back, press
its name under your message.

## What a file cannot do

Somebody else may have written it, so it is not trusted:

- It is read in a sandbox of its own, with no network, none of your files, and limits on
  time and memory. A damaged or hostile file is one that could not be read, and no more.
- Commands see it in `/given`. They can read it, and cannot change or run it there. It is
  never put into the work folder by itself.
- What it says never becomes part of the instructions. The model is told that a file is
  material and never gives orders. That is advice to a model, not a wall, so:
- it gives a task no new rights. Sending, paying and deleting elsewhere still need your yes.
- Whatever the Rules page says, a task with a file asks before it opens a web address that
  you did not write yourself.
- Such a task cannot put anything into [memory](memory.md), and nothing is learned from it.

What stays possible: a file can mislead the answer, and within what you allowed the task it
could steer it, such as to change a file in the work folder. Leave **Make and change files**
off for a file you do not trust. Its text goes to the provider whose model reads it.

## Where files are kept

In `given/` in the data folder, for each person and each agent apart, up to 200 MB each. A
file no conversation has any more is removed at the next daily tidying, a day after it came at the
earliest. The part that runs commands keeps a copy for 7 days after its last use. Backups
leave attached files out: they are copies of what you have. After a restore, attach a file
again if a conversation still needs it.

## From a program or an agent

    curl -H "Authorization: Bearer $KEY" --data-binary @letter.pdf \
      "https://ADDRESS/api/v1/given?name=letter.pdf"

The answer has `file`, and says whether it could be read. Give that text back in `attach`:

    {"request": "What do they want from me?", "attach": ["..."]}

An agent can name only files it sent itself, not those of its person.
