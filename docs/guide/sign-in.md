# Signing in

Everybody signs in with a **passkey**: a face, a finger or the screen lock of their own
device. There are no passwords. Nobody can sign up: a person comes in with an invite
link from an owner. Apple, Discord and Google can say who somebody is, but none of them
opens the door alone.

There are two ways to run it.

| | At home | On the internet |
|---|---|---|
| Who reaches the page | devices on your network | anybody, but only the sign-in page |
| Address | the machine's number or name | a domain you own, over HTTPS |
| First sign-in | a number you allow on the machine, a code or a token | an invite link |
| After that | a passkey, once the page has a name | a passkey, always |
| Codes, tokens, numbers | work | are switched off |

## At home

1. On the device, open the page and choose **Ask to sign in**. It shows a number.
2. On the machine: `zmora allow NUMBER`. It says which device asks and from which
   address, and waits for your yes. With `--look` it only shows this, with `--no` it turns
   the device away.
3. The device goes on by itself. Later ones can be let in from the browser: **Settings,
   Phone and notices, Let a device in**.

The number is no secret. It only names the browser that asked, works for 10 minutes, and
lets in that browser and no other, so you can read it out or send it. Do look at the
device and address before you say yes: somebody else at home could be asking too.

### Passkeys at home

A passkey belongs to a name. It cannot be made for an address of numbers, such as
`10.0.0.20`; browsers do not allow it. Most Linux machines already have a name ending in
`.local`:

    zmora site https://mybox.local:7780

Then trust Zmora's own certificate on each device, as described in [On
your phone](phone.md), open the new address and sign in as before. The first thing it asks
from then on is to make a passkey. Before you do this, check that the device opens
the new address without a warning: browsers refuse passkeys on a page with one.

This was tried in Chromium with a virtual authenticator, not on a real iPhone.

## On the internet

### What you need

1. **A domain**, pointing at this machine or at a proxy before it. Choose it well: passkeys
   belong to that name, and with another one everybody makes new ones.
2. **HTTPS with a certificate browsers trust.** A proxy such as Caddy gets one by itself:

       zmora.example.com {
           reverse_proxy 127.0.0.1:7780
       }

   The proxy must say for whom it asks, in `X-Forwarded-For`; Caddy does. If it does not,
   Zmora refuses the request, because every visitor would look like one from home. Leave
   the port of Zmora itself closed to the internet.
3. **Apple, Discord or Google**, if you want them. All are optional.

**With a Cloudflare tunnel** no port has to be open at home. Make a tunnel, give it the name
`zmora.example.com` and the service `http://ADDRESS:7780`, the address Zmora listens at. Cloudflare
sends `X-Forwarded-For` and has the certificate. It can read what passes through. Two rules for
that name are worth having: block paths that start with `/api` and `/metrics`, unless programs
need them from outside, and switch off e-mail obfuscation and Rocket Loader, which rewrite pages.

### Open it

A new install:

    zmora site https://zmora.example.com --open
    zmora claim

One you use already (your account stays as it is):

    zmora site https://zmora.example.com
    zmora claim
    zmora site --open

Open the link in Safari or Chrome and make your passkey. The same can be done in the browser under
**Settings, Sign-in and invites**. Zmora refuses to open the site while no owner has a passkey or
such a link. Opening ends every session that did not begin with a passkey. From then on nobody
is asked for a code or a token.

The link works once and for a day. It is used up only when the passkey is saved, so breaking off
costs nothing. If it ran out, `zmora claim` makes another; the earlier one then stops working. Once
an owner has a passkey, `zmora claim` refuses. Until somebody does, the page says all this itself.

### Go back

    zmora site --close

The internet is shut out at once, and signing in with a number at home works again. Passkeys are
kept for when you open it again.

### Apple

It costs 99 US dollars a year, for the Apple Developer Program. In the developer account,
under *Certificates, Identifiers & Profiles*:

1. an **App ID** with *Sign in with Apple* switched on;
2. a **Services ID** that uses it. Under *Website URLs* enter the domain, and the return
   address `https://YOUR.DOMAIN/sso/apple/back`;
3. a **key** for *Sign in with Apple*. Apple lets you download the `.p8` file once.

Enter the Services ID, the Team ID, the Key ID and the text of the key on the page. Apple
accepts neither numbers nor `localhost` as an address. Its pages disagree on one point: one says
you must have an app in the App Store that uses Sign in with Apple, the guide for web
sites asks only for the App ID. Expect the second, and check it when you enrol.

People can hide their e-mail address from you. Apple then makes one up, which is only good
for writing to them. An invite for one address does not fit such a person: they take another
service, or you make the invite without an address. Asking Apple again does not help, as it offers
the choice only the first time.

Apple's word for a person belongs to your developer team. If you change the team later, people
sign in with their passkeys as before, but have to link Apple again under **Your account**.

### Discord and Google

Both are free. In the Discord developer portal make an application, open *OAuth2* and add the return
address `https://YOUR.DOMAIN/sso/discord/back`. In the Google Cloud console make an OAuth client of the kind
*Web application* with `https://YOUR.DOMAIN/sso/google/back`. Enter the client ID and
secret on the page.

## Invites

Under **Sign-in and invites**, or on the machine:

    zmora invite                                   # sees only their own work
    zmora invite --owner                           # sees and runs everything
    zmora invite --email ana@example.com --with apple --days 2
    zmora invite --for NAME                        # a new passkey for somebody who lost theirs
    zmora invite list
    zmora invite revoke ID

A link works once and for 7 days, 30 at most. It is shown once; only a fingerprint of it is
kept. With `--email` it fits only somebody whose service confirms that address, with `--with` only that
service. Whoever opens an unbound link first gets in, so send it privately. A link can be
taken back until it is used. Restoring a backup ends all open links.

**When is it used?** Only when the passkey is saved. Opening it, saying who you are, giving
up half way, a preview in a chat, a browser that fails: after all of these the same link
still works, until its end.

**Links opened inside another app.** Discord and others may show the page in a window of their own.
Passkeys do not work in many of those, and Google refuses them. The page notices, starts
nothing, and shows the whole link to open or paste in Safari or Chrome. It goes by how the
window names itself, so it can be wrong: *Try it here anyway* goes on.

**Who is who.** An account belongs to the ID that Apple, Discord or Google gives a person, which stays
the same. The e-mail address is only shown. Two people with one address stay two, and
a changed address changes nothing. An invite for an address checks it once, when it is used.

## If you lose a passkey

From easiest to slowest:

- **It is not lost.** Passkeys in iCloud Keychain or Google Password Manager are on your other devices
  too. On a new computer, choose to use a phone and scan the code.
- **A second passkey**, made under **Your account** on another kind of device.
- **A recovery code.** Ten are shown when you make the first passkey. Each works once and
  leads to a new passkey.
- **An owner** makes a link for you, with `--for`.
- **Apple, Discord or Google**, if linked. This takes 24 hours, and your devices are told at
  once. Whoever gets into your other account can therefore not take this one quietly.
  Signing in with a passkey in that time stops it.

A new passkey made in one of the last three ways signs out all your other devices.

The last way in is the machine itself: whoever can use your user there can do everything.

## What is recorded

Every sign-in, passkey, code, link and change of these settings is in the record, with
the time, the device and the address. Owners see it under **Sign-in and invites**, each person
sees their own under **Your account**. Everybody is told about a change to their own account, and
that notice cannot be switched off.

Passkeys are kept as public keys; codes and links as fingerprints. A copy of the file lets
nobody in. A session lasts 30 days on one device; **Sign out everywhere** ends all of them.

Changing who can get in asks everybody who is not an owner for the passkey again if they last
showed it more than 15 minutes ago. An owner who is already signed in is not asked again — not
for adding an agent, updating, YOLO or other owner admin. Signing in itself still takes the
passkey, and cards for spending, deleting and sending still ask. Plainly: a browser left
signed in as an owner, or a stolen owner session, can do owner admin until the session ends
or is signed out everywhere, so sign out on machines other people use.
