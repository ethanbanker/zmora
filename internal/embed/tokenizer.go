package embed

import (
	"strings"
	"unicode"
)

// The bge-small tokenizer is BERT's uncased WordPiece: lower-case, strip
// accents, split punctuation off, then greedy longest-match against the
// vocabulary with ## continuations. Written out here because the binary
// carries no ML runtime and no unicode-normalisation dependency; the
// accent table covers Latin-1 and the common Latin Extended letters, and
// combining marks are dropped, which is what NFD-then-strip amounts to
// for the text memory holds.

type tokenizer struct {
	vocab map[string]int32
	cls   int32
	sep   int32
	unk   int32
}

func newTokenizer(vocabText string) *tokenizer {
	t := &tokenizer{vocab: map[string]int32{}}
	for i, line := range strings.Split(strings.TrimRight(vocabText, "\n"), "\n") {
		t.vocab[strings.TrimRight(line, "\r")] = int32(i)
	}
	t.cls = t.vocab["[CLS]"]
	t.sep = t.vocab["[SEP]"]
	t.unk = t.vocab["[UNK]"]
	return t
}

// encode is [CLS] pieces [SEP], at most most tokens; the tail is cut, as
// the head of a record (subject, value, claim) is what search matches on.
func (t *tokenizer) encode(text string, most int) []int32 {
	ids := []int32{t.cls}
	for _, word := range basicTokens(text) {
		for _, piece := range t.wordPiece(word) {
			if len(ids) >= most-1 {
				return append(ids, t.sep)
			}
			ids = append(ids, piece)
		}
	}
	return append(ids, t.sep)
}

func basicTokens(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range text {
		switch {
		case r == 0 || r == 0xfffd || unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			// dropped, as BERT drops control and format characters
		case unicode.IsSpace(r):
			flush()
		case isCJK(r):
			flush()
			out = append(out, string(r))
		case isPunct(r):
			flush()
			out = append(out, string(r))
		default:
			if plain := unaccent(unicode.ToLower(r)); plain >= 0 {
				cur.WriteRune(plain)
			}
		}
	}
	flush()
	return out
}

func isPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.IsPunct(r)
}

func isCJK(r rune) bool {
	return (r >= 0x4e00 && r <= 0x9fff) || (r >= 0x3400 && r <= 0x4dbf) ||
		(r >= 0x20000 && r <= 0x2a6df) || (r >= 0xf900 && r <= 0xfaff)
}

var accents = map[rune]rune{}

func init() {
	for _, group := range []string{
		"àáâãäåāăąǎȁȃạảấầẩẫậắằẳẵặa", "çćĉċčc", "ďd", "èéêëēĕėęěȅȇẹẻẽếềểễệe",
		"ĝğġģg", "ĥh", "ìíîïĩīĭįǐȉȋịỉi", "ĵj", "ķk", "ĺļľŀl", "ñńņňŉn",
		"òóôõöōŏőǒȍȏọỏốồổỗộớờởỡợo", "ŕŗřr", "śŝşšșs", "ţťțt",
		"ùúûüũūŭůűųǔȕȗụủứừửữựu", "ýÿŷy", "źżžz",
	} {
		rs := []rune(group)
		for _, r := range rs[:len(rs)-1] {
			accents[r] = rs[len(rs)-1]
		}
	}
}

func unaccent(r rune) rune {
	if r >= 0x300 && r <= 0x36f {
		return -1 // combining mark: dropped by the caller writing nothing
	}
	if plain, ok := accents[r]; ok {
		return plain
	}
	return r
}

func (t *tokenizer) wordPiece(word string) []int32 {
	if len([]rune(word)) > 100 {
		return []int32{t.unk}
	}
	var out []int32
	rest := word
	for len(rest) > 0 {
		found, size := int32(-1), 0
		// Longest piece first; pieces are short, so try every cut.
		for end := len(rest); end > 0; end-- {
			piece := rest[:end]
			if len(out) > 0 {
				piece = "##" + piece
			}
			if id, ok := t.vocab[piece]; ok {
				found, size = id, end
				break
			}
		}
		if found < 0 {
			return []int32{t.unk}
		}
		out = append(out, found)
		rest = rest[size:]
	}
	return out
}
