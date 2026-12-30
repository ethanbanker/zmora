# Another machine

The daemon decides what happens; a hand runs the commands. `zmora up` starts one
hand on the same machine. You can add hands on other Linux machines, so that a task
can run its commands there: on a machine with more memory, or with the files it
needs.

Everything between the daemon and a hand on another machine is encrypted. The
daemon knows the hand by its certificate, and talks to no other.

## What you need

- A second machine with **Linux** that meets the same needs as the first: see
  [What the machine needs](getting-started.md#what-the-machine-needs). Copy the
  `zmora` program to it, or build it there.
- A network between the two that only you use: a home or office network, or
  Tailscale. **The hand must never be on the internet.** Whoever reaches its port
  can try to join it, and a hand runs commands. It refuses to listen on a public
  address, on every address at once (`0.0.0.0`) or on a host name, but it cannot
  tell whether your router passes the port on. Do not forward it.

## 1. Start the hand

On the second machine, pick a folder for its own state and the folder its tasks
work in. Give the machine's own address on your network, such as `10.0.0.6`, and a
port:

    zmora hand --dir ~/.zmora-hand --work ~/zmora-work --addr 10.0.0.6:7711 --name lab

It makes its own key and certificate on the first start, kept in `--dir` and
readable by you only. It prints one line, like this:

    hand https://10.0.0.6:7711 fp=3f9a… code=8c1d…

That line holds the address, the certificate's fingerprint and a join code. The
code works once, for ten minutes. Keep it to yourself: whoever uses it first
joins.

Trusted execution (an owner's work running on the host, see
[Safety](safety.md)) is honoured by the local hand. A hand other machines
reach runs everything sandboxed unless it is started with `--trusted yes`;
say yes only for a machine whose owner means the daemon's owner to have the
host. `--trusted no` turns it off anywhere. Trusted limits are raised by
default and can be set with `--trusted-max-processes`,
`--trusted-max-memory-mb` and `--trusted-max-file-mb`. If you started the hand from a service, the line is in the file
`join-line` in `--dir` instead.

To keep it running, make it a service of your own user. `zmora service install`
is for `zmora up` only; for a hand, put this in
`~/.config/systemd/user/zmora-hand.service`, with your own paths and address:

    [Unit]
    Description=Zmora hand

    [Service]
    ExecStart=%h/bin/zmora hand --dir %h/.zmora-hand --work %h/zmora-work --addr 10.0.0.6:7711 --name lab
    Restart=on-failure

    [Install]
    WantedBy=default.target

and start it with `systemctl --user enable --now zmora-hand`, and
`loginctl enable-linger $USER` so that it keeps running when you sign out. Keep
the same `--dir`: the key and the record of what it ran are there.

## 2. Open the port to the daemon only

Allow the daemon's machine, and nobody else, to reach the hand's port. With `ufw`,
if the daemon's machine is `10.0.0.5`:

    sudo ufw allow from 10.0.0.5 to any port 7711 proto tcp
    sudo ufw deny 7711/tcp

With `firewalld`:

    sudo firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="10.0.0.5" port port="7711" protocol="tcp" accept'
    sudo firewall-cmd --reload

With Tailscale, an ACL that lets only the daemon's machine reach port 7711 of the
hand does the same.

## 3. Join it

Within ten minutes, on the daemon's machine, either open **Hands** in the browser
and paste the line, or give it to:

    zmora hands join

which asks for the line. Do not put the line in the command itself: then it would
be in your shell's history. Only an owner can join a hand.

The daemon checks the certificate against the fingerprint, sends the code, and
gets a token of its own for this hand. From then on the hand answers only to that
token, and the daemon talks to it only when it shows the same certificate. If the
code ran out, stop the hand and start it again: it prints a new line.

## Which hand runs what

A task runs on one hand, chosen when it starts. It stays there: after a restart,
a crash or a retry, its commands go to the same hand. A brief chooses one by name
with `"hand": "lab"`; otherwise it is the first hand, the one `zmora up` started.
A helper runs where the task that made it runs, unless its brief names another.

Its files, its own copy, its results and its artifacts are on that machine, in
that hand's work folder. The daemon reads them from the hand, never from its own
disk.

If a hand cannot be reached, its tasks wait, or stop as they would on one machine,
and say which machine it is. Work never moves to another hand by itself.

## Who may use it

The first hand is for everyone. A hand you join is for owners only, until you let
somebody else use it, on the Machines page or with:

    zmora hands allow lab NAME
    zmora hands deny lab NAME

This is checked at every command, so taking it back also stops their running
tasks from using it.

## Turning off, renaming and removing

    zmora hands off lab        # new commands are refused; on brings it back
    zmora hands rename lab gpu
    zmora hands remove lab

A hand that still runs commands is not removed: stop those tasks or wait. When it
is removed, the daemon asks the hand to forget its token. To use the machine
again, start the hand again and join it with the new line.

## Seeing how it is

`zmora hands`, `zmora doctor`, Health, Rules and the board name every hand and say
whether it works, since when it cannot be reached, whether it runs another
version, and whether it showed another certificate. `/metrics` has `hand_up` for
each.

**showed another certificate than the one it joined with**: the hand's key is not
the one you joined. Somebody may be in between, or the hand's `--dir` was lost.
Nothing was sent to it. If you made the hand anew yourself, remove it and join it
again; if not, find out who answers at that address first.

## The emergency stop

The emergency stop reaches every hand at once. If one does not answer, Zmora says
which, and stops it as soon as it answers again.

## macOS and Windows

Not supported yet, for the daemon or for a hand. A hand needs the Linux sandbox:
user, mount, process, IPC and network namespaces, an overlay mount inside the
user namespace, `pivot_root` and `mount_setattr` to make the rest read-only, and
limits per process. macOS has none of these. A hand there would need another
sandbox, such as one built on Apple's sandbox profiles, or a Linux virtual
machine; nothing of that is built. Until then, a Linux virtual machine on a Mac
can run a hand like any other Linux machine.
