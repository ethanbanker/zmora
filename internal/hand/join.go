package hand

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Joining: a hand that other machines reach makes a code when it starts. It
// works once, for ten minutes. A daemon that shows it gets a token of its own,
// which the hand keeps only as a hash. The hand's own token file does not count
// on the network.

const (
	JoinFor    = 10 * time.Minute
	joinTries  = 5 // wrong codes before the code stops working
	joinedFile = "joined.json"
	lineFile   = "join-line"
	tokenBytes = 32
)

type joined struct {
	ID   string `json:"id"`
	Hash string `json:"hash"` // sha256 of the token
	At   string `json:"at"`
}

type joins struct {
	mu     sync.Mutex
	list   []joined
	code   string // sha256 of the code that works now, or ""
	until  time.Time
	missed int
}

// JoinAnswer is what a daemon gets for a code that works.
type JoinAnswer struct {
	Token  string `json:"token"`
	Ledger string `json:"ledger"`
	Name   string `json:"name"`
}

func hashOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func random(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) loadJoined() error {
	b, err := os.ReadFile(filepath.Join(s.state, joinedFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal(b, &s.joins.list)
}

func (s *Server) saveJoined(list []joined) error {
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return writeDurable(filepath.Join(s.state, joinedFile), b)
}

// allowed checks a bearer token against every token that counts here, all of
// them, in constant time.
func (s *Server) allowed(auth string) bool {
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || tok == "" {
		return false
	}
	yes := 0
	if s.token != "" {
		yes |= subtle.ConstantTimeCompare([]byte(tok), []byte(s.token))
	}
	h := []byte(hashOf(tok))
	s.joins.mu.Lock()
	defer s.joins.mu.Unlock()
	for _, j := range s.joins.list {
		yes |= subtle.ConstantTimeCompare(h, []byte(j.Hash))
	}
	return yes == 1
}

// JoinLine makes a new code and returns the line a person copies to the daemon.
// It is also kept, readable by this user only, in the state folder, until it has
// been used or is too old.
func (s *Server) JoinLine(address, fingerprint string) (line, file string, err error) {
	if !s.opt.Network {
		return "", "", errors.New("only a hand that other machines reach can be joined")
	}
	code, err := random(16)
	if err != nil {
		return "", "", err
	}
	line = fmt.Sprintf("hand https://%s fp=%s code=%s", address, fingerprint, code)
	file = filepath.Join(s.state, lineFile)
	if err := writeDurable(file, []byte(line+"\n")); err != nil {
		return "", "", err
	}
	s.joins.mu.Lock()
	s.joins.code, s.joins.until, s.joins.missed = hashOf(code), time.Now().Add(JoinFor), 0
	s.joins.mu.Unlock()
	time.AfterFunc(JoinFor, func() { s.endCode(hashOf(code)) })
	return line, file, nil
}

// endCode makes a code stop working, if it is still the one.
func (s *Server) endCode(h string) {
	s.joins.mu.Lock()
	defer s.joins.mu.Unlock()
	if s.joins.code == h {
		s.joins.code = ""
		os.Remove(filepath.Join(s.state, lineFile))
	}
}

var errCode = errors.New("this join code is wrong, was used already, or is older than ten minutes. Start the hand again for a new one")

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var in struct{ Code string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil || !s.opt.Network {
		reply(w, 403, map[string]string{"error": errCode.Error()})
		return
	}
	s.joins.mu.Lock()
	defer s.joins.mu.Unlock()
	if s.joins.code == "" || time.Now().After(s.joins.until) ||
		subtle.ConstantTimeCompare([]byte(hashOf(in.Code)), []byte(s.joins.code)) != 1 {
		if s.joins.missed++; s.joins.missed >= joinTries {
			s.joins.code = ""
			os.Remove(filepath.Join(s.state, lineFile))
		}
		reply(w, 403, map[string]string{"error": errCode.Error()})
		return
	}
	token, err := random(tokenBytes)
	id, err2 := random(6)
	if err = errors.Join(err, err2); err != nil {
		reply(w, 500, map[string]string{"error": "no token could be made"})
		return
	}
	list := append(append([]joined{}, s.joins.list...), joined{ID: id, Hash: hashOf(token), At: time.Now().UTC().Format(time.RFC3339)})
	if err := s.saveJoined(list); err != nil {
		reply(w, 500, map[string]string{"error": "the token could not be kept: " + err.Error()})
		return
	}
	s.joins.list, s.joins.code = list, ""
	os.Remove(filepath.Join(s.state, lineFile))
	fmt.Fprintf(os.Stderr, "hand: a daemon joined; it holds token %s\n", id)
	reply(w, 200, JoinAnswer{Token: token, Ledger: s.ledger, Name: s.name})
}

// leave forgets the token the request came with.
func (s *Server) leave(auth string) error {
	h := hashOf(strings.TrimPrefix(auth, "Bearer "))
	s.joins.mu.Lock()
	defer s.joins.mu.Unlock()
	var list []joined
	for _, j := range s.joins.list {
		if j.Hash != h {
			list = append(list, j)
		}
	}
	if err := s.saveJoined(list); err != nil {
		return err
	}
	s.joins.list = list
	return nil
}

// Join shows a code to a hand and returns the token it gives for it. The client
// must be pinned: the code goes nowhere else.
func (c *Client) Join(ctx context.Context, code string) (JoinAnswer, error) {
	var a JoinAnswer
	if c.Pin == "" {
		return a, errors.New("a hand is joined only with the certificate it showed when it made the code")
	}
	err := c.do(ctx, "POST", "/join", map[string]string{"code": code}, &a)
	if err == nil && len(a.Token) < 2*tokenBytes {
		err = errors.New("the hand gave a token that is too short")
	}
	return a, err
}

// Leave asks the hand to forget this client's token.
func (c *Client) Leave(ctx context.Context) error {
	var out struct{}
	return c.do(ctx, "POST", "/leave", nil, &out)
}
