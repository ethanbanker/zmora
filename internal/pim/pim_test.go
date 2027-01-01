package pim

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeIMAP is a mail server enough for search and read: two mails,
// one with an attachment, literals and all.
func fakeIMAP(t *testing.T) (addr string, seen *[]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var cmds []string
	seen = &cmds
	headers := map[string]string{
		"7": "From: Sam <sam@example.com>\r\nTo: ada@example.com\r\nSubject: Lunch?\r\nDate: Fri, 1 Jan 2027 09:00:00 -0800\r\n\r\n",
		"9": "From: Jo <jo@example.com>\r\nTo: ada@example.com\r\nSubject: Invoice 42\r\nDate: Fri, 1 Jan 2027 10:00:00 -0800\r\n\r\n",
	}
	full := "From: Jo <jo@example.com>\r\nTo: ada@example.com\r\nSubject: Invoice 42\r\nDate: Fri, 1 Jan 2027 10:00:00 -0800\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nPlease pay 42.\r\n--x\r\nContent-Type: application/pdf; name=\"invoice.pdf\"\r\nContent-Disposition: attachment; filename=\"invoice.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\nJVBERi0=\r\n--x--\r\n"
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				io.WriteString(conn, "* OK fake ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmds = append(cmds, strings.TrimSpace(line))
					tag, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
					switch {
					case strings.HasPrefix(rest, "LOGIN"):
						if strings.Contains(rest, "wrong") {
							fmt.Fprintf(conn, "%s NO bad password\r\n", tag)
						} else {
							fmt.Fprintf(conn, "%s OK logged in\r\n", tag)
						}
					case strings.HasPrefix(rest, "AUTHENTICATE"):
						fmt.Fprintf(conn, "%s NO no\r\n", tag)
					case strings.HasPrefix(rest, "EXAMINE"), strings.HasPrefix(rest, "SELECT"):
						fmt.Fprintf(conn, "* 2 EXISTS\r\n%s OK opened\r\n", tag)
					case strings.HasPrefix(rest, "UID SEARCH"):
						if strings.Contains(rest, "invoice") || strings.Contains(rest, "Invoice") {
							io.WriteString(conn, "* SEARCH 9\r\n")
						} else {
							io.WriteString(conn, "* SEARCH 7 9\r\n")
						}
						fmt.Fprintf(conn, "%s OK searched\r\n", tag)
					case strings.HasPrefix(rest, "UID FETCH") && strings.Contains(rest, "HEADER"):
						for _, uid := range []string{"9", "7"} {
							if strings.Contains(rest, uid) {
								h := headers[uid]
								fmt.Fprintf(conn, "* 1 FETCH (UID %s BODY[HEADER] {%d}\r\n%s)\r\n", uid, len(h), h)
							}
						}
						fmt.Fprintf(conn, "%s OK fetched\r\n", tag)
					case strings.HasPrefix(rest, "UID FETCH"):
						fmt.Fprintf(conn, "* 2 FETCH (UID 9 BODY[] {%d}\r\n%s)\r\n%s OK fetched\r\n", len(full), full, tag)
					case strings.HasPrefix(rest, "LOGOUT"):
						fmt.Fprintf(conn, "* BYE\r\n%s OK bye\r\n", tag)
						return
					default:
						fmt.Fprintf(conn, "%s BAD unknown\r\n", tag)
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), seen
}

func TestMailSearchAndRead(t *testing.T) {
	addr, seen := fakeIMAP(t)
	m := Mail{IMAP: "imap://" + addr, User: "ada@example.com", Pass: "apppass", Plain: true}
	ctx := context.Background()
	if err := m.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	found, err := m.Search(ctx, "", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 2 || found[0].UID != "9" || found[0].Subject != "Invoice 42" || found[1].Subject != "Lunch?" {
		t.Fatalf("search: %+v", found)
	}
	found, err = m.Search(ctx, "INBOX", "Invoice", 20)
	if err != nil || len(found) != 1 {
		t.Fatalf("query search: %+v %v", found, err)
	}
	msg, err := m.Read(ctx, "", "9")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Body, "Please pay 42.") || len(msg.Attachments) != 1 || msg.Attachments[0] != "invoice.pdf" {
		t.Fatalf("read: %+v", msg)
	}
	joined := strings.Join(*seen, "\n")
	if !strings.Contains(joined, "BODY.PEEK") {
		t.Error("mail was fetched without PEEK, so reading marks it read")
	}
	bad := Mail{IMAP: "imap://" + addr, User: "ada@example.com", Pass: "wrong", Plain: true}
	if err := bad.Probe(ctx); err == nil || !strings.Contains(err.Error(), "app password") {
		t.Errorf("wrong password: %v", err)
	}
	// Unencrypted to a public server: the password never leaves.
	public := Mail{IMAP: "imap://" + addr, User: "ada@example.com", Pass: "apppass"}
	if err := public.Probe(ctx); err == nil || !strings.Contains(err.Error(), "not encrypted") {
		t.Errorf("plain public: %v", err)
	}
}

func fakeSMTP(t *testing.T) (addr string, got *string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var data strings.Builder
	got = new(string)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				io.WriteString(conn, "220 fake\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
						io.WriteString(conn, "250-fake\r\n250 AUTH PLAIN\r\n")
					case strings.HasPrefix(line, "AUTH"):
						io.WriteString(conn, "235 ok\r\n")
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						io.WriteString(conn, "250 ok\r\n")
					case strings.HasPrefix(line, "DATA"):
						io.WriteString(conn, "354 go\r\n")
						for {
							l, err := r.ReadString('\n')
							if err != nil || l == ".\r\n" {
								break
							}
							data.WriteString(l)
						}
						*got = data.String()
						io.WriteString(conn, "250 queued\r\n")
					case strings.HasPrefix(line, "QUIT"):
						io.WriteString(conn, "221 bye\r\n")
						return
					default:
						io.WriteString(conn, "250 ok\r\n")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), got
}

func TestMailSend(t *testing.T) {
	addr, got := fakeSMTP(t)
	m := Mail{SMTP: "smtp://" + addr, User: "ada@example.com", Pass: "apppass", Plain: true}
	if err := m.Send(context.Background(), []string{"jo@example.com"}, nil, "Re: Invoice 42", "Paid, thanks.\nAda"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"From: <ada@example.com>", "To: jo@example.com", "Subject: Re: Invoice 42", "Paid, thanks."} {
		if !strings.Contains(*got, want) {
			t.Errorf("sent mail lacks %q:\n%s", want, *got)
		}
	}
	if err := m.Send(context.Background(), []string{"not an address"}, nil, "x", "y"); err == nil {
		t.Error("bad recipient accepted")
	}
}

// fakeDAV serves discovery (principal, then home set, then
// collections), one calendar with an event, one address book.
func fakeDAV(t *testing.T) (base string, put *string) {
	t.Helper()
	put = new(string)
	mux := http.NewServeMux()
	prop := func(inner string) string {
		return `<?xml version="1.0"?><multistatus xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:A="urn:ietf:params:xml:ns:carddav">` + inner + `</multistatus>`
	}
	resp := func(href, inner string) string {
		return `<response><href>` + href + `</href><propstat><prop>` + inner + `</prop><status>HTTP/1.1 200 OK</status></propstat></response>`
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if user, pass, ok := r.BasicAuth(); !ok || user != "ada@example.com" || pass != "apppass" {
			w.WriteHeader(401)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == "PROPFIND" && r.URL.Path == "/":
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/", `<current-user-principal><href>/principals/ada/</href></current-user-principal><resourcetype><collection/></resourcetype>`)))
		case r.Method == "PROPFIND" && r.URL.Path == "/principals/ada/":
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/principals/ada/", `<C:calendar-home-set><href>/calendars/ada/</href></C:calendar-home-set><A:addressbook-home-set><href>/books/ada/</href></A:addressbook-home-set>`)))
		case r.Method == "PROPFIND" && r.URL.Path == "/calendars/ada/":
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/calendars/ada/", `<resourcetype><collection/></resourcetype>`)+
				resp("/calendars/example/main/", `<displayname>Home</displayname><resourcetype><collection/><C:calendar/></resourcetype>`)))
		case r.Method == "PROPFIND" && r.URL.Path == "/books/ada/":
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/books/ada/", `<resourcetype><collection/></resourcetype>`)+
				resp("/books/ada/main/", `<displayname>Contacts</displayname><resourcetype><collection/><A:addressbook/></resourcetype>`)))
		case r.Method == "REPORT" && r.URL.Path == "/calendars/example/main/":
			ics := "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:1@x\r\nSUMMARY:Dentist\r\nLOCATION:Clinic\r\nDTSTART:20270105T170000Z\r\nDTEND:20270105T180000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/calendars/example/main/1.ics", `<getetag>"a"</getetag><C:calendar-data>`+ics+`</C:calendar-data>`)))
		case r.Method == "REPORT" && r.URL.Path == "/books/ada/main/":
			vcf := "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:Jo Example\r\nEMAIL:jo@example.com\r\nTEL:+1 555 0100\r\nEND:VCARD\r\n"
			w.WriteHeader(207)
			io.WriteString(w, prop(resp("/books/ada/main/jo.vcf", `<getetag>"b"</getetag><A:address-data>`+vcf+`</A:address-data>`)))
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/calendars/example/main/"):
			*put = string(body)
			w.WriteHeader(201)
		default:
			w.WriteHeader(404)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL, put
}

func TestCalendarAndContacts(t *testing.T) {
	base, put := fakeDAV(t)
	ctx := context.Background()
	cal := DAV{Base: base, User: "ada@example.com", Pass: "apppass", Calendar: true, Plain: true, Zone: time.UTC}
	cols, err := cal.Collections(ctx)
	if err != nil || len(cols) != 1 || cols[0].Name != "Home" {
		t.Fatalf("collections: %+v %v", cols, err)
	}
	from := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	events, err := cal.Events(ctx, from, from.AddDate(0, 0, 14))
	if err != nil || len(events) != 1 || events[0].Title != "Dentist" || events[0].Where != "Clinic" ||
		events[0].Start.Hour() != 17 || events[0].Calendar != "Home" {
		t.Fatalf("events: %+v %v", events, err)
	}
	name, err := cal.CreateEvent(ctx, Event{Title: "Lunch, with Sam", Start: from.AddDate(0, 0, 2).Add(12 * time.Hour), End: from.AddDate(0, 0, 2).Add(13 * time.Hour)})
	if err != nil || name != "Home" || !strings.Contains(*put, `SUMMARY:Lunch\, with Sam`) || !strings.Contains(*put, "DTSTART:20270103T120000Z") {
		t.Fatalf("create: %s %v\n%s", name, err, *put)
	}
	books := DAV{Base: base, User: "ada@example.com", Pass: "apppass", Plain: true}
	found, err := books.SearchContacts(ctx, "jo")
	if err != nil || len(found) != 1 || found[0].Name != "Jo Example" || found[0].Emails[0] != "jo@example.com" {
		t.Fatalf("contacts: %+v %v", found, err)
	}
	if found, err = books.SearchContacts(ctx, "nobody"); err != nil || len(found) != 0 {
		t.Fatalf("contacts none: %+v %v", found, err)
	}
	bad := DAV{Base: base, User: "ada@example.com", Pass: "wrong", Calendar: true, Plain: true}
	if err := bad.Probe(ctx); err == nil || !strings.Contains(err.Error(), "app password") {
		t.Errorf("wrong password: %v", err)
	}
}
