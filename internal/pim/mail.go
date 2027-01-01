// Package pim speaks to a person's mail, calendar and contacts where
// they already live: IMAP and SMTP for mail, CalDAV for a calendar,
// CardDAV for contacts, all with an app password. Standard library
// only, like the rest of Zmora. The daemon owns the password and the
// dial fence (public address, or at home when an owner said so); this
// package only speaks the protocols once connected.
package pim

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Mail is one mail account. IMAP and SMTP are server addresses
// (imaps://host:993, smtps://host:465, smtp://host:587 for STARTTLS).
// Plain is set only for a server at home an owner allowed unencrypted.
type Mail struct {
	IMAP, SMTP, User, Pass string
	Plain                  bool
	Dialer                 *net.Dialer
}

func (m Mail) dialer() *net.Dialer {
	if m.Dialer != nil {
		return m.Dialer
	}
	return &net.Dialer{Timeout: 10 * time.Second}
}

func serverAddr(raw, scheme string, port string) (host, addr string, secure bool, err error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", false, fmt.Errorf("that is not a server address such as %s://mail.example.com:%s", scheme, port)
	}
	host = u.Hostname()
	addr = u.Host
	if u.Port() == "" {
		addr = net.JoinHostPort(host, port)
	}
	return host, addr, u.Scheme == scheme+"s", nil
}

// ---- IMAP -------------------------------------------------------------------

type imap struct {
	conn net.Conn
	r    *bufio.Reader
	tag  int
}

// Summary is one mail as a search lists it.
type Summary struct {
	UID     string
	From    string
	Subject string
	Date    string
}

// Message is one mail read in full. Body is plain text; attachments
// are named, never opened.
type Message struct {
	Summary
	To          string
	Body        string
	Attachments []string
}

func (m Mail) openIMAP(ctx context.Context) (*imap, error) {
	host, addr, secure, err := serverAddr(m.IMAP, "imap", "993")
	if err != nil {
		return nil, err
	}
	if !secure && !m.Plain {
		return nil, errors.New("the mail server address is not encrypted (imaps://), so the password was not sent")
	}
	d := m.dialer()
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%s could not be reached: %w", host, err)
	}
	conn := raw
	if secure {
		t := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := t.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, fmt.Errorf("%s did not answer encrypted: %w", host, err)
		}
		conn = t
	}
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	c := &imap{conn: conn, r: bufio.NewReader(conn)}
	greeting, _, err := c.readLine()
	if err != nil || !strings.HasPrefix(greeting, "* OK") && !strings.HasPrefix(greeting, "* PREAUTH") {
		conn.Close()
		return nil, fmt.Errorf("%s did not greet as a mail server", host)
	}
	if !strings.HasPrefix(greeting, "* PREAUTH") {
		if _, err := c.cmd("LOGIN " + quote(m.User) + " " + quote(m.Pass)); err != nil {
			// Some servers refuse LOGIN and want AUTHENTICATE PLAIN.
			plain := base64.StdEncoding.EncodeToString([]byte("\x00" + m.User + "\x00" + m.Pass))
			if _, err2 := c.cmd("AUTHENTICATE PLAIN " + plain); err2 != nil {
				conn.Close()
				return nil, fmt.Errorf("%s does not take that sign-in name and app password. Check both, and that the password is an app password made for mail, not the account's ordinary password", host)
			}
		}
	}
	return c, nil
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s) + `"`
}

var literalRE = regexp.MustCompile(`\{(\d+)\}\r?$`)

// readLine reads one IMAP line, following literals: the returned line
// has each literal replaced by \x00N\x00 and lits holds their bytes.
func (c *imap) readLine() (string, [][]byte, error) {
	var lits [][]byte
	line, err := c.r.ReadString('\n')
	if err != nil {
		return "", nil, err
	}
	for {
		trimmed := strings.TrimRight(line, "\r\n")
		loc := literalRE.FindStringSubmatchIndex(trimmed)
		if loc == nil {
			return trimmed, lits, nil
		}
		n, _ := strconv.Atoi(trimmed[loc[2]:loc[3]])
		if n > 16<<20 {
			return "", nil, errors.New("the mail server sent something too large")
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(c.r, buf); err != nil {
			return "", nil, err
		}
		lits = append(lits, buf)
		rest, err := c.r.ReadString('\n')
		if err != nil {
			return "", nil, err
		}
		line = trimmed[:loc[0]] + "\x00" + strconv.Itoa(len(lits)-1) + "\x00" + rest
	}
}

type imapLine struct {
	text string
	lits [][]byte
}

// cmd runs one command and returns its untagged lines.
func (c *imap) cmd(command string) ([]imapLine, error) {
	c.tag++
	tag := "z" + strconv.Itoa(c.tag)
	if _, err := io.WriteString(c.conn, tag+" "+command+"\r\n"); err != nil {
		return nil, err
	}
	var out []imapLine
	for {
		line, lits, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(line, tag+" ") {
			rest := strings.TrimPrefix(line, tag+" ")
			if strings.HasPrefix(rest, "OK") {
				return out, nil
			}
			return out, errors.New(strings.TrimSpace(rest))
		}
		if strings.HasPrefix(line, "+ ") { // a continuation we did not ask for
			return out, errors.New("the mail server asked for something unexpected")
		}
		out = append(out, imapLine{line, lits})
	}
}

func (c *imap) close() {
	c.conn.SetDeadline(time.Now().Add(2 * time.Second))
	c.cmd("LOGOUT")
	c.conn.Close()
}

func (c *imap) examine(folder string) error {
	if folder == "" {
		folder = "INBOX"
	}
	if _, err := c.cmd("EXAMINE " + quote(folder)); err != nil {
		if _, err2 := c.cmd("SELECT " + quote(folder)); err2 != nil {
			return fmt.Errorf("there is no folder %q the server will open", folder)
		}
	}
	return nil
}

// Probe signs in and opens the inbox, and nothing more. It is what
// connecting runs before anything is saved.
func (m Mail) Probe(ctx context.Context) error {
	c, err := m.openIMAP(ctx)
	if err != nil {
		return err
	}
	defer c.close()
	return c.examine("INBOX")
}

var wordDecoder = &mime.WordDecoder{CharsetReader: func(charset string, r io.Reader) (io.Reader, error) {
	return charsetReader(charset, r), nil
}}

func decodeWords(s string) string {
	if out, err := wordDecoder.DecodeHeader(s); err == nil {
		return out
	}
	return s
}

func summaryOf(uid string, header []byte) Summary {
	s := Summary{UID: uid}
	msg, err := mail.ReadMessage(bytes.NewReader(header))
	if err != nil {
		return s
	}
	s.From = decodeWords(msg.Header.Get("From"))
	s.Subject = decodeWords(msg.Header.Get("Subject"))
	if d, err := msg.Header.Date(); err == nil {
		s.Date = d.Format("2006-01-02 15:04")
	} else {
		s.Date = msg.Header.Get("Date")
	}
	return s
}

var uidRE = regexp.MustCompile(`\bUID (\d+)`)

// Search finds mail matching query (sender, subject or text), newest
// first. An empty query is the newest mail in the folder.
func (m Mail) Search(ctx context.Context, folder, query string, count int) ([]Summary, error) {
	if count < 1 || count > 50 {
		count = 20
	}
	c, err := m.openIMAP(ctx)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := c.examine(folder); err != nil {
		return nil, err
	}
	criteria := "ALL"
	if q := strings.TrimSpace(query); q != "" {
		charset := ""
		for _, r := range q {
			if r > 127 {
				charset = "CHARSET UTF-8 "
				break
			}
		}
		criteria = charset + "(OR (OR FROM " + quote(q) + " SUBJECT " + quote(q) + ") TEXT " + quote(q) + ")"
	}
	lines, err := c.cmd("UID SEARCH " + criteria)
	if err != nil {
		return nil, fmt.Errorf("the mail server would not search: %w", err)
	}
	var uids []string
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l.text, "* SEARCH"); ok {
			uids = append(uids, strings.Fields(rest)...)
		}
	}
	sort.Slice(uids, func(i, j int) bool {
		a, _ := strconv.Atoi(uids[i])
		b, _ := strconv.Atoi(uids[j])
		return a > b
	})
	if len(uids) > count {
		uids = uids[:count]
	}
	if len(uids) == 0 {
		return nil, nil
	}
	lines, err = c.cmd("UID FETCH " + strings.Join(uids, ",") + " (UID BODY.PEEK[HEADER])")
	if err != nil {
		return nil, fmt.Errorf("the mail server would not show those mails: %w", err)
	}
	byUID := map[string]Summary{}
	for _, l := range lines {
		uid := uidRE.FindStringSubmatch(l.text)
		if uid == nil || len(l.lits) == 0 {
			continue
		}
		byUID[uid[1]] = summaryOf(uid[1], l.lits[0])
	}
	var out []Summary
	for _, uid := range uids {
		if s, ok := byUID[uid]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// Read is one mail in full, by the UID a search gave.
func (m Mail) Read(ctx context.Context, folder, uid string) (Message, error) {
	if _, err := strconv.Atoi(uid); err != nil {
		return Message{}, errors.New("id is the number email_search gave")
	}
	c, err := m.openIMAP(ctx)
	if err != nil {
		return Message{}, err
	}
	defer c.close()
	if err := c.examine(folder); err != nil {
		return Message{}, err
	}
	lines, err := c.cmd("UID FETCH " + uid + " (UID BODY.PEEK[])")
	if err != nil {
		return Message{}, fmt.Errorf("the mail server would not show that mail: %w", err)
	}
	for _, l := range lines {
		if len(l.lits) > 0 {
			return parseMessage(uid, l.lits[0]), nil
		}
	}
	return Message{}, errors.New("that mail is not in this folder any more; search again")
}

func parseMessage(uid string, raw []byte) Message {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return Message{Summary: Summary{UID: uid}, Body: string(raw)}
	}
	out := Message{To: decodeWords(msg.Header.Get("To"))}
	out.UID = uid
	out.From = decodeWords(msg.Header.Get("From"))
	out.Subject = decodeWords(msg.Header.Get("Subject"))
	if d, err := msg.Header.Date(); err == nil {
		out.Date = d.Format("2006-01-02 15:04")
	} else {
		out.Date = msg.Header.Get("Date")
	}
	out.Body, out.Attachments = textOf(textproto.MIMEHeader(msg.Header), msg.Body)
	return out
}

// charsetReader turns the charsets mail actually uses into UTF-8.
// Unknown ones pass through; most mail is UTF-8 already.
func charsetReader(charset string, r io.Reader) io.Reader {
	switch strings.ToLower(charset) {
	case "iso-8859-1", "iso-8859-15", "windows-1252", "latin1":
		b, _ := io.ReadAll(r)
		var sb strings.Builder
		for _, c := range b {
			sb.WriteRune(rune(c))
		}
		return strings.NewReader(sb.String())
	}
	return r
}

func decodedBody(header textproto.MIMEHeader, r io.Reader) []byte {
	switch strings.ToLower(header.Get("Content-Transfer-Encoding")) {
	case "base64":
		b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, r))
		return b
	case "quoted-printable":
		b, _ := io.ReadAll(quotedprintable.NewReader(r))
		return b
	}
	b, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	return b
}

// textOf pulls the plain text out of a mail, naming attachments.
func textOf(header textproto.MIMEHeader, body io.Reader) (string, []string) {
	media, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || media == "" {
		media = "text/plain"
	}
	if strings.HasPrefix(media, "multipart/") {
		var text, htmlText string
		var attachments []string
		mr := multipart.NewReader(body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			disposition, dparams, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			if disposition == "attachment" {
				name := dparams["filename"]
				if name == "" {
					_, p, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
					name = p["name"]
				}
				if name == "" {
					name = "unnamed"
				}
				attachments = append(attachments, decodeWords(name))
				io.Copy(io.Discard, part)
				continue
			}
			t, more := textOf(part.Header, part)
			attachments = append(attachments, more...)
			partMedia, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
			if partMedia == "text/html" && htmlText == "" {
				htmlText = t
			} else if text == "" {
				text = t
			}
		}
		if text == "" {
			text = stripHTML(htmlText)
		}
		return text, attachments
	}
	b := decodedBody(header, body)
	if charset := params["charset"]; charset != "" {
		b, _ = io.ReadAll(charsetReader(charset, bytes.NewReader(b)))
	}
	return string(b), nil
}

var tagStrip = regexp.MustCompile(`(?s)<[^>]+>`)

func stripHTML(s string) string {
	s = regexp.MustCompile(`(?i)<br\s*/?>|</p>|</div>`).ReplaceAllString(s, "\n")
	s = tagStrip.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// ---- SMTP -------------------------------------------------------------------

// Send sends one plain-text mail. The caller has already had the
// person's yes on a card showing these exact words.
func (m Mail) Send(ctx context.Context, to, cc []string, subject, body string) error {
	if m.SMTP == "" {
		return errors.New("this mail account has no sending server; connect it again with one, or it can only read")
	}
	from, err := mail.ParseAddress(m.User)
	if err != nil {
		return errors.New("the sign-in name of this mail account is not a mail address, so mail cannot be sent from it; reconnect it with the address as the sign-in name")
	}
	for _, a := range append(slicesClone(to), cc...) {
		if _, err := mail.ParseAddress(a); err != nil {
			return fmt.Errorf("%q is not a mail address", a)
		}
	}
	host, addr, secure, err := serverAddr(m.SMTP, "smtp", "465")
	if err != nil {
		return err
	}
	d := m.dialer()
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("%s could not be reached: %w", host, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		raw.SetDeadline(deadline)
	}
	conn := raw
	if secure {
		t := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := t.HandshakeContext(ctx); err != nil {
			raw.Close()
			return fmt.Errorf("%s did not answer encrypted: %w", host, err)
		}
		conn = t
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		raw.Close()
		return fmt.Errorf("%s did not answer as a sending server: %w", host, err)
	}
	defer client.Close()
	if !secure {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("%s would not start encryption: %w", host, err)
			}
		} else if !m.Plain {
			return fmt.Errorf("%s does not offer encryption, so the password was not sent", host)
		}
	}
	if err := client.Auth(smtp.PlainAuth("", m.User, m.Pass, host)); err != nil {
		return fmt.Errorf("%s does not take that sign-in name and app password for sending", host)
	}
	if err := client.Mail(from.Address); err != nil {
		return err
	}
	for _, a := range append(slicesClone(to), cc...) {
		addr, _ := mail.ParseAddress(a)
		if err := client.Rcpt(addr.Address); err != nil {
			return fmt.Errorf("%s would not take mail for %s: %w", host, a, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	id := make([]byte, 8)
	rand.Read(id)
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\n", from.String(), strings.Join(to, ", "))
	if len(cc) > 0 {
		fmt.Fprintf(&b, "Cc: %s\r\n", strings.Join(cc, ", "))
	}
	fmt.Fprintf(&b, "Subject: %s\r\nDate: %s\r\nMessage-ID: <%s@zmora>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n",
		mime.QEncoding.Encode("utf-8", subject), time.Now().Format(time.RFC1123Z), hex.EncodeToString(id))
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	if !strings.HasSuffix(b.String(), "\r\n") {
		b.WriteString("\r\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("the sending server did not take the mail: %w", err)
	}
	return client.Quit()
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }
