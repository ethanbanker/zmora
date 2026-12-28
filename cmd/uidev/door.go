package main

import (
	"time"

	"zmora/internal/daemon"
	"zmora/internal/name"
)

func door(step string) daemon.DoorPage {
	all := []daemon.DoorService{{Kind: "apple", Name: "Apple", Href: "#"}, {Kind: "discord", Name: "Discord", Href: "#"}, {Kind: "google", Name: "Google", Href: "#"}}
	p := daemon.DoorPage{Shell: daemon.Shell{App: name.App, Title: "Sign in"}, Step: step, Services: all, By: "Maya", Person: "sam", To: "/me", Until: ts(-22 * time.Hour)}
	switch step {
	case "in-near":
		p.Step, p.Weak = "in", true
	case "first-near":
		p.Step, p.Weak = "first", true
	case "join-who":
		p.May = true
	case "join-only":
		p.Step, p.Only = "join-who", "sam@example.com"
	case "join-new":
		p.Name, p.Known = "Sam", "Apple"
	case "passkey":
		p.May = true
	case "allow", "allow-new", "allow-pass":
		p.Step, p.Services = "allow", nil
		p.Allow = &daemon.AllowAsk{App: "Duet", Where: "app.example.com", To: "/allow?x=1", New: daemon.AgentItem{Name: "Duet", Rights: daemon.Rights{Files: true, TaskUSD: 1, DayUSD: 5}}}
		if step == "allow-pass" {
			p.Person = ""
		}
		if step == "allow" {
			for _, n := range []string{"Duet", "Muse"} {
				p.Allow.Accounts = append(p.Allow.Accounts, daemon.AgentItem{ID: n, Name: n, Can: []string{"Make and change files in its own folder, agents/" + n, "No web"}, Rights: daemon.Rights{TaskUSD: 5, DayUSD: 25}})
			}
		}
	case "codes":
		for _, c := range []string{"ABCD", "EFGH", "JKLM", "NPQR", "STUV", "WXYZ", "2345", "67AB", "CDEF", "GHJK"} {
			p.Codes = append(p.Codes, c+"-7QXM-P2RT-WK4N")
		}
	}
	return p
}

func account(state string) daemon.MePage {
	p := daemon.MePage{Shell: shell(state, "Your account"), Address: "https://zmora.example.com", Here: true, Open: true, Codes: 9,
		Passkeys: []daemon.PasskeyItem{{ID: "a", Name: "Safari on iPhone", Made: ts(400 * time.Hour), Used: ts(2 * time.Hour), Synced: true, Works: true},
			{ID: "b", Name: "Chrome on Windows", Made: ts(90 * time.Hour), Works: true}},
		Linked:   []daemon.Linked{{Kind: "apple", ID: "1", Email: "x7k2@privaterelay.example.com", Made: ts(400 * time.Hour)}},
		Services: []daemon.DoorService{{Kind: "discord", Name: "Discord", Href: "#"}, {Kind: "google", Name: "Google", Href: "#"}},
		Log: []daemon.AccessNote{{At: ts(2 * time.Hour), Who: "maya", What: "signed in with a passkey", Device: "Safari on iPhone", From: "192.0.2.14"},
			{At: ts(90 * time.Hour), Who: "maya", What: "added a passkey for maya", Device: "Chrome on Windows", From: "192.0.2.20"}}}
	switch state {
	case "fresh":
		p.Address, p.Here, p.Open, p.Passkeys, p.Linked, p.Services, p.Codes = "", false, false, nil, nil, nil, 0
	case "trouble":
		p.Reset, p.ResetAt = "waiting", ts(-20*time.Hour)
	}
	return p
}

func access(state string) daemon.AccessPage {
	host := "zmora.example.com"
	p := daemon.AccessPage{Shell: shell(state, "Sign-in and invites"), Address: "https://" + host, Host: host, Open: true, Here: true, People: []string{"maya", "sam"},
		Ready: []daemon.DoorService{{Kind: "apple", Name: "Apple"}},
		Invites: []daemon.InviteItem{{ID: "i1", By: "maya", About: "for ana@example.com, with Apple", Made: ts(3 * time.Hour), Ends: ts(-160 * time.Hour), State: "open"},
			{ID: "i2", By: "maya", Made: ts(4 * time.Hour), Ends: ts(-20 * time.Hour), State: "open"}},
		Past: []daemon.InviteItem{{ID: "i0", By: "maya", Made: ts(300 * time.Hour), Ends: ts(140 * time.Hour), State: "used", UsedBy: "sam"}},
		Log: []daemon.AccessNote{{At: ts(3 * time.Hour), Who: "maya", What: "made an invite for ana@example.com, with Apple", Device: "Safari on iPhone", From: "192.0.2.14"},
			{At: ts(300 * time.Hour), Who: "sam", What: "sam joined with an invite and a passkey", Device: "Chrome on Android", From: "198.51.100.7"}}}
	for i, k := range [][2]string{{"apple", "Apple"}, {"discord", "Discord"}, {"google", "Google"}} {
		s := daemon.ServiceItem{Kind: k[0], Name: k[1], Host: host, Back: "https://" + host + "/sso/" + k[0] + "/back"}
		if i == 0 && state != "fresh" {
			s.On, s.ID, s.Team, s.KeyID = true, "com.example.zmora.web", "ABCDE12345", "KEY1234567"
		}
		p.Services = append(p.Services, s)
	}
	switch state {
	case "fresh":
		p.Address, p.Host, p.Open, p.Here, p.Ready, p.Invites, p.Past, p.Log, p.NotYet = "", "", false, false, nil, nil, nil, nil, "it needs an address first"
	case "quiet":
		p.New = &daemon.InviteMade{ID: "i3", Link: "https://" + host + "/join#k3Jx9mQ2vT7pRw5nLz8cYb4s", Ends: ts(-167 * time.Hour)}
	}
	return p
}
