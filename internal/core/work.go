package core

// Work is a piece of work on the list that agents from outside share. One of them takes
// it and does it with its own means; the harness only keeps two from doing the same.
type Work struct {
	ID      string   `json:"id"`
	Project string   `json:"project,omitempty"`
	Title   string   `json:"title"`
	About   string   `json:"about,omitempty"`
	State   string   `json:"state"`
	For     string   `json:"for,omitempty"`   // the id of the only agent that may take it
	Look    bool     `json:"look,omitempty"`  // its person looks before it counts as done
	Lands   bool     `json:"lands,omitempty"` // zmora land builds it in, tests it and puts it live; it tells the person
	Areas   []string `json:"areas,omitempty"` // what nobody else touches meanwhile: files, folders or names
	Holder  string   `json:"holder,omitempty"`
	Held    string   `json:"held,omitempty"`  // the name of the holder, as it was then
	Until   string   `json:"until,omitempty"` // when the hold ends if nothing more is heard
	SizeUSD float64  `json:"size_usd,omitempty"`
	UsedUSD float64  `json:"used_usd,omitempty"` // of the agents' own means, as they say
	Order   float64  `json:"order"`
	Made    string   `json:"made"`
	MadeBy  string   `json:"made_by"`
}

const (
	WorkOpen    = "open"
	WorkTaken   = "taken"
	WorkAsks    = "asks" // its holder needs something from the person
	WorkLook    = "look" // finished, says its holder; the person looks
	WorkDone    = "done"
	WorkDropped = "dropped"
)

// Ended: nobody does anything about it any more.
func (w Work) Ended() bool { return w.State == WorkDone || w.State == WorkDropped }

// WorkChanged is one step in its story, with the work as it is from then on.
type WorkChanged struct {
	Work    Work    `json:"work"`
	What    string  `json:"what"` // added, took, says, asks, finished, gave back, answered, ...
	By      string  `json:"by"`
	Agent   string  `json:"agent,omitempty"` // the id, when an agent did it
	Note    string  `json:"note,omitempty"`
	UsedUSD float64 `json:"used_usd,omitempty"` // more of its own means since the last time
}

// Credit is what an agent can use elsewhere each day, and loses if it does not.
type Credit struct {
	Agent  string  `json:"agent"`
	DayUSD float64 `json:"day_usd"` // 0 takes it away
	Ends   string  `json:"ends,omitempty"`
	// Unused is set when its person was told that this much would be lost today.
	Unused float64 `json:"unused,omitempty"`
	Name   string  `json:"name,omitempty"` // of the agent, then
	Free   int     `json:"free,omitempty"` // things on the list it could take, then
}
