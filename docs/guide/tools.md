# Your own tools

Besides `shell`, `web_get`, `network_shell` and [the browser](browser.md), tasks can call programs of yours:
something that sends a mail, reads a calendar or switches a light. You list them
in a JSON file and give it to the part that runs commands, the hand.

## The file

A list of tools. [`examples/tools.json`](../../examples/tools.json) has two.

    [
      {
        "name": "send_mail",
        "class": "external-write",
        "description": "Send one plain-text mail. A person sees the exact mail first.",
        "input": {
          "type": "object",
          "properties": {"to": {"type": "string"}, "subject": {"type": "string"}, "body": {"type": "string"}},
          "required": ["to", "subject", "body"]
        },
        "command": ["/usr/local/bin/send-mail", "--from-stdin"]
      }
    ]

| Field | |
|---|---|
| `name` | Lower-case letters, digits and `_`, 2 to 41 characters, starting with a letter. Not the name of a built-in tool |
| `class` | `read`, `work`, `external-read`, `external-write`, `destructive` or `spend`. It decides who may call it and whether it needs a yes; see [Safety](safety.md) |
| `description` | What it does, for the model. Required |
| `input` | A JSON schema of type `object`. Fields in `required` have to be there, and text fields not empty, before anybody is asked to approve |
| `command` | The program and its fixed arguments. The program needs an absolute path, and has to exist when the hand starts |

The hand refuses to start when the file has a mistake, and says which. A field
it does not know is a mistake too, so that a typo cannot quietly drop a limit.

## Starting with tools

    zmora up --tools ~/tools.json

To start it with the machine, give the same to the service:

    zmora service install --tools ~/tools.json

Both check the file first and keep its full path, so the service finds it from
wherever it starts. After you change the file, start again: `zmora up` refuses a
hand that is still running with other tools than the file says, and asks you to
stop it first.

The **Rules** page lists every tool the hand has: what it can do, in words, and
whether it is built in, from your tools file or from an MCP server.

### A hand of its own

On another machine, or to run the parts yourself:

    zmora hand --dir ~/.zmora/hand --work ~/zmora-work --tools ~/tools.json
    zmora daemon --data ~/.zmora --hand-token-file ~/.zmora/hand/token --web 127.0.0.1:7780

The hand listens on `127.0.0.1:7711` unless `--addr` says otherwise; then give the
daemon the same with `--hand http://ADDRESS`. That is for one machine only. A hand on
another machine is encrypted and joined instead: see [Another machine](hands.md).

## How a tool runs

- The hand runs the command as it is: **outside the sandbox**, as your user, with
  the hand's own environment. Only put programs there that you trust with that.
- The model's input arrives as JSON on standard input. It is never part of the
  command line, so nothing a model writes is read as an option or a command.
- `ZMORA_CALL_ID` holds the call's id, which is the same if the call is ever
  asked about again.
- It starts in the work folder, or in the person's own folder for somebody who is
  not an owner.
- Its standard output and error together are the result. An exit code other than
  0 is a failure. Of a longer output the model sees the first and last 2048
  bytes; all of it is kept in the data folder, and the task's later `shell`
  commands can search it.
- It is ended after 30 minutes, with everything it started.

## MCP servers

A program that offers tools over MCP, the Model Context Protocol, on its
standard input and output, can be named in the tools file. The file is then an
object, with your own tools under `tools`:

    {
      "tools": [],
      "mcp": [
        {
          "name": "files",
          "command": "/usr/local/bin/files-mcp",
          "args": ["--root", "/srv/shared"],
          "env": {"FILES_MODE": "plain"},
          "class": "read",
          "classes": {"delete_file": "destructive", "write_file": "work"},
          "timeout_s": 300
        }
      ]
    }

| Field | |
|---|---|
| `name` | Lower-case letters and digits, at most 20. Its tools are called `NAME_TOOL`, such as `files_read_file` |
| `command`, `args` | The program, with an absolute path, and its arguments |
| `env` | Its whole environment. It gets nothing else, not even `PATH` |
| `class` | The class of each of its tools that `classes` does not name |
| `classes` | The class of one tool, by the name the server gives it |
| `timeout_s` | How long one call may take, at most 1800 seconds, which is also the default |

- A tool with no class in the file is `external-write`: a person approves every
  call. What the server says about a tool, such as that it only reads, changes
  nothing.
- When the hand starts, it starts each server and asks for its tools. Their
  descriptions are the server's own words: they reach the model and the Rules
  page shortened, and marked as not checked.
- A server that cannot be started or does not answer adds no tools, and the
  Rules page says why. So does a tool whose name does not fit or whose input is
  not a JSON object.
- If a server's list of tools changes after the start, or it says so, none of its
  tools is used again until you have looked at them and started the hand again.
- A server that ends is started again for the next call. A call it broke off
  is not repeated: it may have done something, so the task stops and you decide,
  as after a crash.
- The output of a call is limited like that of other tools, and one answer may
  be at most 4 MB.
- A server runs in the work folder, as your user and outside the sandbox, like
  your own tools. Only name servers you trust with that.

## Who may call it

- The brief has to grant the tool's class: `read`, `work`, `external-read` (or
  `web-read`) or `external-write`.
- `destructive` and `spend` cannot be granted. A worker or deep task may ask for
  such a tool one call at a time, and a person says yes or no each time.
- `external-write`, `destructive` and `spend` always need a yes, with the exact
  input shown. `work` and `external-read` need one if an owner says so.
- `web_get` also needs one for an address the task was not given in its brief or
  in a page it read, unless an owner turned that off. See
  [Safety](safety.md#web-addresses-a-task-made-up). Your own tools of the
  `external-read` class are not looked at this way: what they send is up to them.
- A task with its own copy of the files cannot call tools of the work class,
  because they would change the real files.
- An orchestrator calls no tools; its helpers do.

If you change a tool's class or command, approvals given for the old one no longer
start anything.
