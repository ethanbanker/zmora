package main

import (
	"strings"

	"zmora/internal/daemon"
	"zmora/internal/model"
)

func projectItems(state string) (open, closed []daemon.ProjectItem) {
	if state == "fresh" {
		return nil, nil
	}
	open = []daemon.ProjectItem{
		{Project: model.Project{ID: "garden-shop", Name: "Garden shop", Folder: "projects/garden-shop", Added: ts(400 * h), Agents: []string{"a1"},
			About: "A small web shop for seeds. Prices are in euros and include VAT. Ask me before you change the start page."}, Running: 2, Needs: 1, Tasks: 48, Cost: 11.62, Last: ts(4 * m)},
		{Project: model.Project{ID: "kitchen", Name: "Kitchen", Folder: "house/kitchen", Added: ts(90 * h)}, Tasks: 3, Cost: .21, Last: ts(20 * h)},
	}
	closed = []daemon.ProjectItem{{Project: model.Project{ID: "trip", Name: "Trip to Lisbon", Folder: "projects/trip", Added: ts(3000 * h), Closed: ts(700 * h)}, Tasks: 12, Last: ts(700 * h)}}
	if state == "hostile" {
		open[0].Name, open[0].About = "<script>alert(1)</script>"+rtl, "<img src=x onerror=alert(1)>"+rtl+strings.Repeat("averyverylongword", 40)
	}
	if state == "quiet" {
		open[0].Needs, open[0].Running = 0, 0
	}
	return open, closed
}

func projects(state string) daemon.ProjectsPage {
	p := daemon.ProjectsPage{Shell: shell(state, "Projects"), Yours: true}
	p.Items, p.Closed = projectItems(state)
	if state == "trouble" {
		p.Form, p.Problem = daemon.ProjectForm{Name: "Garden", Folder: "projects/garden-shop/new"}, "the folder projects/garden-shop/new belongs to the project Garden shop; two projects cannot share files"
	}
	return p
}

func project(state, id string) daemon.ProjectPage {
	open, closed := projectItems(state)
	p := daemon.ProjectPage{Shell: shell(state, "Garden shop"), Yours: true}
	if state == "fresh" {
		p.P.Project = model.Project{ID: "new", Name: "New", Folder: "projects/new"}
		return p
	}
	p.P = open[0]
	if id == "trip" {
		p.P = closed[0]
	}
	p.Folder = "/home/you/work/" + p.P.Folder
	home := chat(state, "")
	p.Say = daemon.ChatPage{Shell: p.Shell, In: daemon.ProjectRef{ID: p.P.ID, Name: p.P.Name}, May: home.May, Accounts: []string{"GitHub"}}
	for _, c := range home.Recent {
		c.In = daemon.ProjectRef{}
		p.Chats = append(p.Chats, c)
	}
	p.Running, p.Queued, p.Ended = rows(state)
	if state != "quiet" && state != "hostile" {
		p.Pending = pending()[:1]
	}
	for i, f := range []string{"site/shop/index.html", "reports/links.md", "prices.csv"} {
		p.Files = append(p.Files, daemon.ProjectFile{Name: f, Href: "/tasks/t-70/files/0", When: ts(h * 3)})
		if state == "hostile" && i == 0 {
			p.Files[0].Name = "a/<b>" + rtl + strings.Repeat("x", 300)
		}
	}
	who := people("busy").Agents
	p.Agents, p.Others = who[:1], who[1:2]
	p.Memory = memory("busy", "").Items[:2]
	p.TodayUSD, p.MonthUSD = .84, 7.31
	return p
}
