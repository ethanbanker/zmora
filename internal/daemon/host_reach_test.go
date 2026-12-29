package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A name leads to Zmora when Zmora's own token comes back through it, though the name is
// not yet one the page answers to and the request comes from outside. A guessed token,
// or another server, does not count; nothing else is answered on that path.
func TestReachesFindsOnlyThisZmora(t *testing.T) {
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, reachPath) {
			answerReach(w, r)
			return
		}
		http.Error(w, "This name is not known here", 403)
	}))
	defer front.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reaches(ctx, front.URL); err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(front.URL + reachPath + "0123456789abcdef0123456789abcdef")
	if err != nil || res.StatusCode != 404 {
		t.Fatalf("a token nobody made: %v %v", err, res.StatusCode)
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("zmora ")) }))
	defer other.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if reaches(ctx2, other.URL) == nil {
		t.Fatal("another server counted as Zmora")
	}
}
