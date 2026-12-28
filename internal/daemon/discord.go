package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zmora/internal/name"
)

const (
	discordHello = name.App + " will send its notices here."
	discordTest  = "A test from " + name.App + ". Notices arrive here."
)

var discordHTTP = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("it redirects elsewhere")
}}

// Task text can come from a model. In a channel it must stay text: no hidden
// links, no pings.
var plainDiscord = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, ">", `\>`, "[", `\[`, "]", `\]`, "#", `\#`)

// postDiscord sends a line to a webhook. Its address is a secret, so no error
// from here contains it.
func postDiscord(ctx context.Context, hook, text string) error {
	rs := []rune(text)
	b, err := json.Marshal(map[string]any{
		"content":          plainDiscord.Replace(string(rs[:min(len(rs), 900)])), // escaped it is still under Discord's 2,000
		"allowed_mentions": map[string]any{"parse": []string{}},
		"flags":            4, // no link previews
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", hook, bytes.NewReader(b))
	if err != nil {
		return errors.New("the Discord address is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := discordHTTP.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // the outer one names the address
		}
		return fmt.Errorf("Discord could not be reached: %w", err)
	}
	res.Body.Close()
	switch {
	case res.StatusCode < 300:
		return nil
	case res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404:
		return errors.New("Discord does not know this webhook any more; make a new one and paste it under People")
	}
	return fmt.Errorf("Discord answered %d", res.StatusCode)
}
