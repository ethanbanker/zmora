package core

// Passkey tools let a chat see why its person can or cannot sign in with a passkey, and
// give them a card to make one: on a new phone, or after they lost theirs. The link on
// the card is for the person's eyes; the model never sees it.

const (
	PasskeyCheck = "passkey_check" // reads; never asks
	PasskeyNew   = "passkey_new"   // a card for the person's own new passkey
)

func IsPasskeyTool(tool string) bool { return tool == PasskeyCheck || tool == PasskeyNew }

var passkeyTools = []Tool{
	{Name: PasskeyCheck, Class: ClassRead, Description: "Why your person can or cannot sign in to Zmora with a passkey: Zmora's web address, whether it leads to this Zmora, and which passkeys they have and where. Use it when they ask why they were not asked for a passkey, or cannot sign in.",
		Input: fields("")},
	{Name: PasskeyNew, Class: ClassRead, Description: "Gives your person a card in this chat to make a new passkey for themselves, at Zmora's web address: for a new phone, or when they lost the one they had. Wait for it; it says when they made it. Their other passkeys stay until they remove them under Me.",
		Input: fields("")},
}

func init() { Inside = append(Inside, passkeyTools...) }

// passkeyProblem: only a person's own chat, never an agent's or a helper's.
func passkeyProblem(t Task, tool string) string {
	if sp := t.Spec; !sp.Chat || sp.Agent != nil || sp.ParentID != "" {
		return tool + ": only in a person's own chat"
	}
	return ""
}
