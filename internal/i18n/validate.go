package i18n

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"text/template"

	"golang.org/x/text/language"
)

type Problem struct {
	Locale  string
	Key     string
	Message string
}

func (p Problem) String() string {
	if p.Key == "" {
		return fmt.Sprintf("%s: %s", p.Locale, p.Message)
	}
	return fmt.Sprintf("%s: %s: %s", p.Locale, p.Key, p.Message)
}

type ProblemsError []Problem

func (e ProblemsError) Error() string {
	lines := make([]string, len(e))
	for i, p := range e {
		lines[i] = p.String()
	}
	return "i18n: " + strings.Join(lines, "\n       ")
}

var placeholderRE = regexp.MustCompile(`{{-?\s*\.([A-Za-z_][A-Za-z0-9_]*)`)

func placeholdersOf(m msg) []string {
	set := map[string]struct{}{}
	for _, text := range m.forms {
		for _, match := range placeholderRE.FindAllStringSubmatch(text, -1) {
			set[match[1]] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func checkTemplates(m msg) error {
	for form, text := range m.forms {
		if _, err := template.New("").Parse(text); err != nil {
			return fmt.Errorf("form %s: %w", form, err)
		}
	}
	return nil
}

// Validate checks every non-source locale has exactly the source's keys,
// every message parses as a Go template, placeholders match the source,
// and the reserved format.date key exists.
func Validate(raw map[language.Tag]map[string]msg) []Problem {
	var problems []Problem
	src, ok := raw[SourceLocale]
	if !ok {
		return []Problem{{Locale: SourceLocale.String(), Message: "source locale missing"}}
	}
	if _, ok := src[DateLayoutKey]; !ok {
		problems = append(problems, Problem{Locale: SourceLocale.String(), Key: DateLayoutKey, Message: "reserved key missing"})
	}
	for k, m := range src {
		if err := checkTemplates(m); err != nil {
			problems = append(problems, Problem{Locale: SourceLocale.String(), Key: k, Message: err.Error()})
		}
	}
	for tag, msgs := range raw {
		if tag == SourceLocale {
			continue
		}
		loc := tag.String()
		for k := range src {
			if _, ok := msgs[k]; !ok {
				problems = append(problems, Problem{Locale: loc, Key: k, Message: "missing translation"})
			}
		}
		for k, m := range msgs {
			sm, ok := src[k]
			if !ok {
				problems = append(problems, Problem{Locale: loc, Key: k, Message: "key not in source locale"})
				continue
			}
			if err := checkTemplates(m); err != nil {
				problems = append(problems, Problem{Locale: loc, Key: k, Message: err.Error()})
				continue
			}
			want, got := placeholdersOf(sm), placeholdersOf(m)
			if strings.Join(want, ",") != strings.Join(got, ",") {
				problems = append(problems, Problem{Locale: loc, Key: k, Message: fmt.Sprintf("placeholders %v do not match source %v", got, want)})
			}
		}
	}
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].Locale != problems[j].Locale {
			return problems[i].Locale < problems[j].Locale
		}
		if problems[i].Key != problems[j].Key {
			return problems[i].Key < problems[j].Key
		}
		return problems[i].Message < problems[j].Message
	})
	return problems
}

func toNumber(v any) (num float64, isInt bool, ok bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true, true
	case int8:
		return float64(x), true, true
	case int16:
		return float64(x), true, true
	case int32:
		return float64(x), true, true
	case int64:
		return float64(x), true, true
	case uint:
		return float64(x), true, true
	case uint8:
		return float64(x), true, true
	case uint16:
		return float64(x), true, true
	case uint32:
		return float64(x), true, true
	case uint64:
		return float64(x), x <= math.MaxInt64, true
	case float32:
		f := float64(x)
		return f, f == math.Trunc(f) && math.Abs(f) < 1e15, true
	case float64:
		return x, x == math.Trunc(x) && math.Abs(x) < 1e15, true
	}
	return 0, false, false
}
