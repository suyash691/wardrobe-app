package i18n

import (
	"regexp"
	"strings"
)

var pseudoLetters = map[rune]rune{
	'a': 'å', 'b': 'ƀ', 'c': 'ç', 'd': 'ð', 'e': 'é', 'f': 'ƒ', 'g': 'ĝ', 'h': 'ĥ',
	'i': 'î', 'j': 'ĵ', 'k': 'ķ', 'l': 'ļ', 'm': 'ɱ', 'n': 'ñ', 'o': 'ö', 'p': 'þ',
	'q': 'ǫ', 'r': 'ŕ', 's': 'š', 't': 'ţ', 'u': 'û', 'v': 'ṿ', 'w': 'ŵ', 'x': 'ẋ',
	'y': 'ý', 'z': 'ž',
	'A': 'Å', 'B': 'Ɓ', 'C': 'Ç', 'D': 'Ð', 'E': 'É', 'F': 'Ƒ', 'G': 'Ĝ', 'H': 'Ĥ',
	'I': 'Î', 'J': 'Ĵ', 'K': 'Ķ', 'L': 'Ļ', 'M': 'Ṃ', 'N': 'Ñ', 'O': 'Ö', 'P': 'Þ',
	'Q': 'Ǫ', 'R': 'Ŕ', 'S': 'Š', 'T': 'Ţ', 'U': 'Û', 'V': 'Ṿ', 'W': 'Ŵ', 'X': 'Ẍ',
	'Y': 'Ý', 'Z': 'Ž',
}

var actionRE = regexp.MustCompile(`{{.*?}}`)

// Template actions are left intact; only the literal text between them is
// transformed, then the whole string is bracketed and padded by a third.
func pseudoLocalize(src map[string]msg) map[string]msg {
	out := make(map[string]msg, len(src))
	for k, m := range src {
		if strings.HasPrefix(k, FormatKeyPrefix) {
			out[k] = m
			continue
		}
		forms := make(map[string]string, len(m.forms))
		for form, text := range m.forms {
			forms[form] = pseudoText(text)
		}
		out[k] = msg{forms: forms}
	}
	return out
}

func pseudoText(s string) string {
	letters := 0
	var sb strings.Builder
	sb.WriteByte('[')
	last := 0
	for _, span := range actionRE.FindAllStringIndex(s, -1) {
		letters += writePseudo(&sb, s[last:span[0]])
		sb.WriteString(s[span[0]:span[1]])
		last = span[1]
	}
	letters += writePseudo(&sb, s[last:])
	sb.WriteString(" " + strings.Repeat("~", (letters+2)/3) + "]")
	return sb.String()
}

func writePseudo(sb *strings.Builder, s string) int {
	n := 0
	for _, r := range s {
		if m, ok := pseudoLetters[r]; ok {
			sb.WriteRune(m)
			n++
			continue
		}
		sb.WriteRune(r)
	}
	return n
}
