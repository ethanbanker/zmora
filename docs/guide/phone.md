# On your phone

Zmora can sit on the home screen of a phone like an app. It opens on the
conversation, puts anything that needs a yes on top, and can send notices.

## What it takes

The phone must reach the machine, so start Zmora on an address of your network,
not on `127.0.0.1`:

    zmora up --web 10.0.0.20:7780

Phones allow notices only over HTTPS with a certificate they trust. You need no
domain and no account for that: Zmora makes a certificate authority of its own on
first start and answers HTTP and HTTPS on the same port. The authority can vouch
only for private addresses and this page's own names, not for other web sites. Its
key is in the data folder. If you have a certificate already, use
`--cert FILE --key FILE` and skip the certificate steps.

## iPhone and iPad

You need iOS 16.4 or later, and Safari for these steps.

1. Have a way in ready: Safari and the app sign in separately. The easiest is **Ask to
   sign in**, and `zmora allow NUMBER` on the machine; see [Signing in](sign-in.md). On an
   open site it is your passkey, and steps 2 to 4 fall away.
2. On the phone, open `http://10.0.0.20:7780/phone` in Safari and tap **this
   certificate**, then **Allow**.
3. In the Settings app: **Profile Downloaded**, then **Install**.
4. In Settings: **General, About, Certificate Trust Settings**. Switch it on there.
   Without this step the page opens with a warning and notices do not work.
5. Open `https://10.0.0.20:7780/phone` in Safari. Tap **Share**, then **Add to
   Home Screen**.
6. Open it from the home screen, sign in, go to **More, Phone and
   notices**, and tap **Turn on notices here**. Then **Send a test**.

To undo it: remove the app from the home screen, and the profile under **General,
VPN & Device Management**.

## Android and computers

Add the certificate as a trusted authority, open the `https` address, and choose
**Install app** in the browser's menu. The page shows the same steps.

## What you are told

Each person chooses for themselves, for all their devices:

| Kind | When |
|---|---|
| Something needs your yes or no | work waits for your answer |
| Something stopped or went wrong | a task did not work out, a sign-in ended, a budget is used up, another provider took over |
| Longer work is finished | a task that took over a minute has ended |
| The regular check found something | you hear nothing while all is well |

[Reminders](reminders.md) come always, and at their time, because you set each one yourself.

**Quiet hours** hold notices until morning and then send what is left, as one
notice if it is a lot. What needs your yes can be let through.

A notice shows the title of the task, or the text of a reminder. It never holds what a task
found or wrote.

## Other ways

- **ntfy** needs none of the steps above: install the ntfy app, choose a topic
  with a long name, and enter its address. On the public server anybody who knows
  the name can read along, and the server sees the text. You can run your own.
- **Discord**: the address of a channel's webhook, under People.
- Email and text messages are not built in. Both need an account with somebody
  who sends them, and text messages cost money. A program named under `notify` in
  `config.json` can send them.

## What does not work

- A tab in Safari gets no notices, only the app on the home screen.
- You cannot say yes from the lock screen. A notice opens the request, so that you
  see exactly what will run first.
- A notice reaches you anywhere, the page only if you have opened it to the
  internet ([Signing in](sign-in.md)). Otherwise the phone needs a way into your network,
  such as a VPN.
- Notices go through Apple, Google or Mozilla. They are encrypted, so these
  services see that one was sent and when, not what it says.
- They can be late or lost, for example while the phone is off. If the service does
  not take one, Zmora tries again; once it is taken, nobody tells Zmora whether it
  arrived. What needs you stays on the page.
- Without a connection the app says so. It shows no old pages, because it keeps
  none on the phone.
- iOS can end the subscription of an app that is not opened for a long time. The
  device then leaves the list, and you turn notices on again.
