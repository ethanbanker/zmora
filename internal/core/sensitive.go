package core

import (
	"regexp"
	"strings"
)

// Sensitive-data routing (Dec 30, 2026, local-model guardrails). The
// local helper model is a refusal-removed build: what keeps sensitive
// material away from it is the harness, not the model. A brief is
// sensitive when it says so (sensitive: true, set by whoever wrote the
// brief — the orchestrator flagging what it is handing down) or when
// the brief itself carries the shapes below: a credential, a card or
// account number, a personal or medical identifier with its value.
//
// The classifier is deliberately narrow, because the cost of a false
// positive is real work leaving the free local tier for no reason:
// naming a thing is not carrying it. "Add a password field", "validate
// credit card numbers", "the medical records page", token counts, git
// hashes, dates, phone numbers and email addresses are ordinary briefs
// and stay local. A label needs a value after it (password: …), a card
// number needs its check digit, an IBAN its checksum. The reason
// returned names the kind only, never the matched text: it goes on
// timelines and route lines, and the value must not be copied there.

var (
	// A credential with its value: "password is …", "api_key=…".
	// The value must not be a word that makes it prose ("password is
	// required", "token is counted") — those are briefs about code.
	credentialRE = regexp.MustCompile(`(?i)\b(password|passwd|passphrase|client[ _-]?secret|api[ _-]?key|access[ _-]?key|secret[ _-]?key|auth[ _-]?token|access[ _-]?token|private[ _-]?key)\b\s*(?:is|:|=)\s*["']?([^\s"']{4,})`)
	// Known credential shapes, wherever they stand.
	tokenShapeRE = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|gho_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[bap]-[A-Za-z0-9-]{10,}|AKIA[A-Z0-9]{16}|za_[A-Za-z0-9_-]{16,}|zk_[A-Za-z0-9_-]{16,})\b|-----BEGIN [A-Z ]*PRIVATE KEY-----|\bBearer\s+[A-Za-z0-9._-]{24,}`)
	// A JWT: three base64url parts, the first naming its header.
	jwtRE = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	// A labelled identifier with a value: "SSN: 123-…", "date of
	// birth is …", "bank account 12345678". The label alone, as in a
	// brief about a form that collects one, does not match.
	identifierRE = regexp.MustCompile(`(?i)\b(ssn|social security(?: number)?|date of birth|dob|passport(?: number| no\.?)?|driver'?s licen[cs]e(?: number| no\.?)?|bank account(?: number)?|account number|routing number|iban|credit card(?: number)?|card number|cvv|medical record(?: number)?|patient id|health insurance(?: id| member(?: id| number)?)?|member id)\b\s*(?:is|:|=|#)?\s*["']?([A-Za-z0-9][A-Za-z0-9 ./-]{2,})`)
	// A US social security number standing alone.
	ssnRE = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	// Card-shaped digit runs, grouped or not; the check digit decides.
	cardRE = regexp.MustCompile(`\b(?:\d[ -]?){12,18}\d\b`)
	// IBAN-shaped; the mod-97 checksum decides.
	ibanRE = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`)
)

// proseValues are words that follow a credential or identifier label in
// a brief about code, not in one carrying the thing itself.
var proseValues = map[string]bool{
	"required": true, "optional": true, "field": true, "fields": true,
	"input": true, "form": true, "page": true, "check": true,
	"validation": true, "count": true, "counts": true, "counted": true,
	"reset": true, "change": true, "changed": true, "policy": true,
	"stored": true, "hashed": true, "missing": true, "empty": true,
	"the": true, "a": true, "an": true, "not": true, "never": true,
	"in": true, "on": true, "for": true, "from": true, "to": true,
}

func proseValue(v string) bool {
	f := strings.Fields(strings.ToLower(v))
	if len(f) == 0 {
		return true
	}
	return proseValues[strings.Trim(f[0], `"'.,;:()[]`)]
}

// SensitiveReason says why a brief is sensitive work, or "". It reads
// the goal and brief — what a helper would be handed — and the flag.
// It never quotes the matched material.
func SensitiveReason(sp Spec) string {
	if sp.Sensitive {
		return "marked sensitive in the brief"
	}
	text := sp.Goal + "\n" + sp.Brief
	if m := credentialRE.FindStringSubmatch(text); m != nil && !proseValue(m[2]) {
		return "a credential with its value in the brief"
	}
	if tokenShapeRE.MatchString(text) || jwtRE.MatchString(text) {
		return "a credential-shaped string in the brief"
	}
	if m := identifierRE.FindStringSubmatch(text); m != nil && !proseValue(m[2]) && identifierValue(m[2]) {
		return "a personal, financial or medical identifier with its value in the brief"
	}
	if ssnRE.MatchString(text) {
		return "a social-security-shaped number in the brief"
	}
	for _, m := range cardRE.FindAllString(text, -1) {
		if luhn(m) {
			return "a payment-card-shaped number in the brief"
		}
	}
	for _, m := range ibanRE.FindAllString(text, -1) {
		if ibanOK(m) {
			return "an IBAN-shaped number in the brief"
		}
	}
	return ""
}

// identifierValue: the thing after the label looks like a value — it
// carries a digit, or it is a date — not like the next word of a
// sentence about a form.
func identifierValue(v string) bool {
	return strings.ContainsAny(v, "0123456789")
}

// SensitiveLocalOK reports whether sensitive work may still run on a
// local/small model for this spec, by an explicit owner choice: the
// brief's sensitive_local_ok on a top-level brief (a person's own; the
// daemon strips it from delegate briefs and plain agent seats, so a
// model cannot override its own reroute), or the chat already locked
// to a provider/model or set local-only by its person. The choice is
// in the record either way: the spec is the task.created event, and
// the route reason names the override when it applies.
func SensitiveLocalOK(sp Spec) bool {
	return sp.SensitiveLocalOK && sp.ParentID == "" || sp.LocalOnly || sp.Locked()
}

// SensitiveKeptLocal is SensitiveReason with the override applied:
// "" means nothing keeps this brief off a local/small model.
func SensitiveKeptLocal(sp Spec) string {
	if SensitiveLocalOK(sp) {
		return ""
	}
	return SensitiveReason(sp)
}

func luhn(s string) bool {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	// All one digit, or a plain run, is a placeholder, not a card.
	same := true
	for i := 1; i < len(digits); i++ {
		if digits[i] != digits[0] {
			same = false
		}
	}
	if same {
		return false
	}
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func ibanOK(s string) bool {
	s = strings.ReplaceAll(s, " ", "")
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	// Move the first four to the end, letters as numbers, mod 97 == 1.
	rem := 0
	for _, r := range s[4:] + s[:4] {
		switch {
		case r >= '0' && r <= '9':
			rem = (rem*10 + int(r-'0')) % 97
		case r >= 'A' && r <= 'Z':
			rem = (rem*100 + int(r-'A') + 10) % 97
		default:
			return false
		}
	}
	return rem == 1
}
