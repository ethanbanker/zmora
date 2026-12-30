package memory

import (
	"strconv"
	"strings"
)

// Spelled-out numbers. A retracted code "4417" came back as a chunk
// saying "the gate opens with four four one seven": value-string
// matching cannot see that echo, and neither can a similarity sweep
// that treats the words as ordinary tokens. Numbers are therefore
// folded to digits wherever values are compared and wherever a
// retracted value is looked for in text. This is the deterministic
// part of Hindsight's embedding-similarity retraction sweep; it needs
// no model and it cannot hallucinate a match.

var numberWords = map[string]int{
	"zero": 0, "oh": 0, "one": 1, "two": 2, "three": 3, "four": 4,
	"five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9,
	"ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13,
	"fourteen": 14, "fifteen": 15, "sixteen": 16, "seventeen": 17,
	"eighteen": 18, "nineteen": 19, "twenty": 20, "thirty": 30,
	"forty": 40, "fifty": 50, "sixty": 60, "seventy": 70,
	"eighty": 80, "ninety": 90,
}

// foldNumbers rewrites spelled-out numbers in a token list as digits.
// A run of single-digit words is a code read aloud ("four four one
// seven" is 4417, not 4+4+1+7); a tens word followed by a unit is one
// number ("eighty seven" is 87); hundred/thousand compose as usual
// ("two thousand twenty eight" is 2028). A lone number word folds too,
// so "three years" and "3 years" compare equal as values.
func foldNumbers(tokens []string) []string {
	var out []string
	for i := 0; i < len(tokens); {
		if _, ok := numberWords[tokens[i]]; !ok && tokens[i] != "hundred" && tokens[i] != "thousand" {
			out = append(out, tokens[i])
			i++
			continue
		}
		// A run of single digits, at least two long, is a code.
		if n, ok := numberWords[tokens[i]]; ok && n < 10 {
			j := i
			var digits strings.Builder
			for j < len(tokens) {
				m, ok := numberWords[tokens[j]]
				if !ok || m >= 10 {
					break
				}
				digits.WriteByte(byte('0' + m))
				j++
			}
			if j-i >= 2 {
				out = append(out, digits.String())
				i = j
				continue
			}
		}
		// Otherwise compose one number: [unit hundred] [tens] [unit],
		// with thousand scaling what came before it.
		total, current, j := 0, 0, i
		for j < len(tokens) {
			w := tokens[j]
			switch {
			case w == "hundred":
				if current == 0 {
					current = 1
				}
				current *= 100
			case w == "thousand":
				if current == 0 {
					current = 1
				}
				total += current * 1000
				current = 0
			case w == "and" && j > i && j+1 < len(tokens) && isNumberWord(tokens[j+1]):
				// "two thousand and twenty eight"
			default:
				n, ok := numberWords[w]
				if !ok {
					goto done
				}
				current += n
			}
			j++
		}
	done:
		if j == i { // a bare "hundred" with nothing before it is a word
			out = append(out, tokens[i])
			i++
			continue
		}
		out = append(out, strconv.Itoa(total+current))
		i = j
	}
	return out
}

func isNumberWord(w string) bool {
	_, ok := numberWords[w]
	return ok || w == "hundred" || w == "thousand"
}

// digitsOf is a value as a bare digit string, or "" when it is not a
// number: "4,417" and "four four one seven" both give "4417".
func digitsOf(value string) string {
	folded := foldNumbers(split(strings.ReplaceAll(norm(value), ",", "")))
	if len(folded) != 1 {
		return ""
	}
	for _, r := range folded[0] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return folded[0]
}

// spelledDigits finds digit strings spelled out in text, as codes are
// read aloud: every run of number words, folded. "gate opens with
// four four one seven" yields "4417".
func spelledDigits(text string) []string {
	var out []string
	for _, tok := range foldNumbers(split(norm(text))) {
		if tok != "" && digitsOf(tok) == tok && len(tok) >= 2 {
			out = append(out, tok)
		}
	}
	return out
}
