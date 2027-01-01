package core

// Mail, calendar and contacts of a connected account. The tools are
// Zmora's own and fixed, whatever service is behind them (Gmail,
// iCloud, Fastmail, a server at home): the daemon signs in with the
// app password its person gave under Accounts or on a connect card,
// and no model ever sees it. Reading needs the accounts capability;
// sending mail and adding an event are external-write, so a card with
// the exact words always comes first. With nothing connected the
// tools say so and name the way to connect, instead of the model
// improvising through a sign-in page.

var pimTools = []Tool{
	{Name: "email_search", Class: ClassExternalRead, Description: "Search connected mail, newest first: id, date, from, subject. No account connected: connect_account gmail/icloudmail/fastmail/mail.",
		Input: fields("", "query: words in sender, subject or text; leave out for newest", "folder: INBOX unless named", "#count: 1-50, default 20", "account: name or id; leave out if one")},
	{Name: "email_read", Class: ClassExternalRead, Description: "Read one mail in full by email_search id. Attachments named, not opened.",
		Input: fields("id", "id: from email_search", "folder: where found; leave out for INBOX", "account: name or id; leave out if one")},
	{Name: "email_send", Class: ClassExternalWrite, Description: "Send plain-text mail from the connected account. Card with the exact mail first.",
		Input: fields("to subject body", "to: addresses, comma separated", "subject: subject line", "body: whole text", "cc: comma separated; leave out for none", "account: name or id; leave out if one")},
	{Name: "calendar_list", Class: ClassExternalRead, Description: "List connected-calendar events. None connected: connect_account icloudcalendar/fastmailcalendar/calendar.",
		Input: fields("", "from: day like 2027-01-31; leave out for today", "#days: 1-62, default 14", "account: name or id; leave out if one")},
	{Name: "calendar_create", Class: ClassExternalWrite, Description: "Add an event to the connected calendar. Card with the exact event first.",
		Input: fields("title start", "title: what it is", "start: 2027-01-31 09:00 their clock, or date alone for all day", "end: like start; leave out for an hour", "where: place", "notes: anything else", "account: name or id; leave out if one")},
	{Name: "contacts_search", Class: ClassExternalRead, Description: "Search connected contacts by name, address or number. None connected: connect_account icloudcontacts/fastmailcontacts/contacts.",
		Input: fields("query", "query: name or part of one", "account: name or id; leave out if one")},
}

// Not in Inside: a task is offered these only when an account of
// that kind is connected (daemon accountTools, like other account
// tools), so they cost no standing prompt where there is no mail,
// calendar or contacts to reach, and the writing tools appear only
// where the account may change things. IsInside still answers true
// for them: the harness runs them itself, never a hand.

// IsPIMTool reports whether a tool reads or writes mail, calendar or
// contacts of a connected account.
func IsPIMTool(tool string) bool {
	for _, x := range pimTools {
		if x.Name == tool {
			return true
		}
	}
	return false
}

// PIMTools are the tools one mail, calendar or contacts account gives
// a task that just connected it. send is what its person allowed:
// without it the writing tool is not offered at all.
func PIMTools(speaks string, send bool) []Tool {
	var want []string
	switch speaks {
	case "mail":
		want = []string{"email_search", "email_read"}
		if send {
			want = append(want, "email_send")
		}
	case "caldav":
		want = []string{"calendar_list"}
		if send {
			want = append(want, "calendar_create")
		}
	case "carddav":
		want = []string{"contacts_search"}
	}
	var out []Tool
	for _, x := range pimTools {
		if in(x.Name, want) {
			out = append(out, x)
		}
	}
	return out
}

// pimProblem: mail, calendar and contacts are the person's own, so a
// task reaches them only with the accounts capability in its brief
// (a chat ticks it), or when it just connected the account itself and
// the tools joined it. An agent from outside gets none of it.
func pimProblem(t Task, tool string) string {
	sp := t.Spec
	switch {
	case sp.Private():
		return tool + ": the agent that started this has no access to accounts"
	case !in(CapAccounts, sp.Capabilities) && !in(tool, t.Joined):
		return tool + " needs the accounts capability, which this task was not granted. If the work needs it, use blocked now and name the account, so your person can grant it or connect one; do not improvise through a sign-in page"
	}
	return ""
}
