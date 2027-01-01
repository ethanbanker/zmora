# Your accounts elsewhere

A task can use GitHub, GitLab, Todoist, Notion, Home Assistant, your mail, calendar and
contacts, or anything else that takes a key, without ever seeing that key.

## Connect one

1. Open **Settings, Accounts** and pick the service.
2. Follow the link to the page where that service makes keys. Give the key as little as it
   needs: only some repositories, and only reading if nothing should change.
3. Paste the key there. It is tried once before it is saved, and never shown again.
4. Tick **It may ask to change things there** only if you want that.

If your page can be reached from the internet and you are not an owner, you show your passkey first. An owner who is already signed in is not asked again.

Never paste a key in a chat. A chat is stored, and models read it. If Zmora sees a key of a
well-known kind in what you write, it refuses the message and keeps nothing of it. It does
not know every kind.

## Mail, calendar and contacts

Gmail, iCloud Mail, Calendar and Contacts, and Fastmail are listed by name; any other
server — your own, or one on a NAS at home — goes under **Mail (another server)**,
**Calendar (another server)** or **Contacts (another server)**. These speak the old open
protocols (IMAP and SMTP, CalDAV, CardDAV) with an **app password**: a password the
service makes for one program, which you can delete there at any time without changing
your ordinary password. The form links to the page that makes one. Give your sign-in
name (usually your mail address) and the app password; Zmora signs in once before
saving anything, so a wrong one is refused there and then. A task can also ask in a
chat, and the same form appears on a card; the password never goes through the chat.

Then a task that may use your accounts gets `email_search`, `email_read`,
`calendar_list` and `contacts_search` to read, and — only if you ticked that the
account may change things — `email_send` and `calendar_create`, each on a card showing
the exact mail or event first. Reading mail does not mark it read, and attachments are
named, not opened. A repeating event is listed at the time it was made, marked as
repeating; its later times are not worked out yet.

Google Calendar and Outlook.com mail take only their own sign-in, no app password, so
they are not listed. If such a service offers a connector, it can come in that way
instead; see [Connectors](connectors.md).

## What a task can do with it

| | Needs a yes | Which tasks |
|---|---|---|
| Read | No | A chat or task where **Use your accounts** is ticked, or a brief with the `accounts` capability |
| Change, add or delete something | Yes, each time. You see where it goes and all that is sent | The same, if it may also send things out |

Your accounts are yours alone: tasks of other people here do not see them, and neither do
agents from outside. They work on the first machine only.

A task that may use accounts, and whatever it hands on, always asks before it opens a web
address nobody gave it. That holds also if you switched that rule off, because such an
address could carry out what was read.

## Take one away

**Remove** deletes the key here at once; it needs no passkey. A change that still waits for
its yes then does nothing. Backups made before still hold the key, so delete it at the
service too.

## What this does not protect against

- **What was read is seen by the model's provider**, like everything a task reads.
- **What was read can end up in a file, a note or memory**, and other tasks may read those.
- **Text in an account can try to give orders**, such as an issue written by a stranger. It
  cannot widen what the task may do.
- **A service that changes things on a GET** would do so without a yes. Those listed here
  do not. Check that before you connect something else.
- **An answer that repeats the key** has it blanked out, also in the usual encodings. A
  service that scrambled it in another way would get past that.
- **The keys are in a file that only the account Zmora runs under can read.** They are not
  encrypted, so whoever is that user or root on the machine can read them.
