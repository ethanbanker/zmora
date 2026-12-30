package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// A browser that a task uses and its person can watch and take over. Looking takes the
// right to read the web; typing and pressing takes the right to send things, and a yes
// for the whole list of steps.

const (
	Browse    = "browse"
	BrowseAct = "browse_act"
)

// BrowserCommand marks the two tools as the hand's browser.
var BrowserCommand = []string{"zmora:browser"}

// BrowserTools are offered by a hand that has a browser.
var BrowserTools = []Tool{
	{Name: Browse, Class: ClassExternalRead, Command: BrowserCommand,
		Description: `Look at a page in a real browser that your person can watch; their sign-ins persist between tasks. For pages web_get cannot read, that need a sign-in, or where something has to be filled in — never scrape a site with shell instead. Give url to open an address, or link with the number of a link on the page; new_tab: true opens url in a new tab, tab: N switches to tab N (tabs are listed in the result). With neither you see the page as it is now. Things on it are shown as [3 button "Search"]. more: true scrolls to the end first; scroll: pixels scrolls by that much; links: true adds the addresses; shot: true also saves a screenshot file you can show your person. Downloads land in the folder named in the result. You cannot type passwords or codes: if a page wants a sign-in, use blocked and ask your person to press "Take over" on the browser, sign in, and give it back.`,
		Input:       json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"link":{"type":"integer"},"more":{"type":"boolean"},"links":{"type":"boolean"},"shot":{"type":"boolean"},"tab":{"type":"integer"},"new_tab":{"type":"boolean"},"scroll":{"type":"integer"}}}`)},
	{Name: BrowseAct, Class: ClassExternalWrite, Command: BrowserCommand,
		Description: `Type and press on the page that browse shows. Give all steps up to the next new page at once: your person sees them and says yes once. site is the host of the page. Each step has do (type, press, choose or enter), at (the number of the thing) and says (its words exactly as browse shows them); type also has text, choose has the option as text. enter presses the Enter key in a field. It returns the page afterwards. Following a link needs only browse.`,
		Input:       json.RawMessage(`{"type":"object","properties":{"site":{"type":"string"},"steps":{"type":"array","items":{"type":"object","properties":{"do":{"type":"string","enum":["type","press","choose","enter"]},"at":{"type":"integer"},"says":{"type":"string"},"text":{"type":"string"}},"required":["do","at","says"]}}},"required":["site","steps"]}`)},
}

// IsBrowser reports whether a call goes to the hand's browser.
func IsBrowser(command []string) bool { return len(command) == 1 && command[0] == BrowserCommand[0] }

// BrowseInput is what browse takes.
type BrowseInput struct {
	URL    string `json:"url"`
	Link   int    `json:"link"`
	More   bool   `json:"more"`
	Links  bool   `json:"links"`
	Shot   bool   `json:"shot"`
	Tab    int    `json:"tab"`
	NewTab bool   `json:"new_tab"`
	Scroll int    `json:"scroll"`
}

// BrowseStep is one thing done on a page.
type BrowseStep struct {
	Do   string `json:"do"`
	At   int    `json:"at"`
	Says string `json:"says"`
	Text string `json:"text,omitempty"`
}

// BrowseSteps is what browse_act takes.
type BrowseSteps struct {
	Site  string       `json:"site"`
	Steps []BrowseStep `json:"steps"`
}

const mostSteps = 20

// ReadSteps reads the input of browse_act. Nobody is asked about steps that cannot be done,
// or that hold anything besides what a person is shown.
func ReadSteps(input json.RawMessage) (BrowseSteps, error) {
	var in BrowseSteps
	d := json.NewDecoder(strings.NewReader(string(input)))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return in, fmt.Errorf("browse_act: %w", err)
	}
	switch {
	case in.Site == "" || strings.ContainsAny(in.Site, "/ \n"):
		return in, errors.New("browse_act: site has to be the host of the page, such as www.example.com")
	case len(in.Steps) == 0 || len(in.Steps) > mostSteps:
		return in, fmt.Errorf("browse_act: give 1 to %d steps", mostSteps)
	}
	for i, s := range in.Steps {
		switch {
		case !in4(s.Do):
			return in, fmt.Errorf("browse_act: step %d: do is type, press, choose or enter", i+1)
		case s.At < 1 || strings.TrimSpace(s.Says) == "":
			return in, fmt.Errorf("browse_act: step %d needs at and says, as browse shows them", i+1)
		case s.Do == "choose" && s.Text == "":
			return in, fmt.Errorf("browse_act: step %d needs text, the option to choose", i+1)
		case (s.Do == "press" || s.Do == "enter") && s.Text != "":
			return in, fmt.Errorf("browse_act: step %d: only type and choose have text", i+1)
		}
	}
	return in, nil
}

func in4(do string) bool { return in(do, []string{"type", "press", "choose", "enter"}) }

// BrowserTaken records that a person has the browser, or gave it back. What they did there
// is not recorded. Browser is the task or conversation it belongs to.
type BrowserTaken struct {
	By      string `json:"by"`
	Browser string `json:"browser"`
}
