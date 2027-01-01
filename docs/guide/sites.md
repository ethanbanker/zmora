# Published sites

Ask in a chat for a dashboard, a report or a page that should stay live, and
your agent can publish it at its own address, like `/sites/morning-board`,
behind your sign-in. It is listed under **Sites**, where you can open it,
publish a page yourself, or take one down.

A site is yours: another person on the same machine cannot open it, read its
data or take it down, and does not see it in their list. An owner can see
everybody's. Two people may each have a site of the same name; each opens
their own.

Publishing the same name again replaces the page in place, so an address you
bookmarked keeps working and shows the new version.

## Keeping one fresh

A site can carry data beside its page (`data.json`). The page polls its data
and redraws, so the numbers can change without the page being rebuilt: a
schedule, or a later task, replaces only the data. Ask for that when you ask
for the dashboard — “publish it, and refresh its numbers every morning” — and
the schedule it sets keeps the same address current.

## What a page cannot do

A published page is written by an agent, so it runs as a stranger, like a
file preview: its scripts run, but in an origin of their own, with no part
in your sign-in. It loads nothing from elsewhere, sends nothing out, and can
reach exactly one address: its own data. That address carries a token that
changes every time the page is republished, so an address copied out of an
old page stops working.

Sites are not public. There is no setting that opens one to the internet;
whoever opens the address signs in first, as everywhere else here.
