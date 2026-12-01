// Package i18n wraps go-i18n with the project's rules: locale files are
// validated against the source locale at load time, a pseudo-locale is
// generated, numbers and dates in arguments are formatted per locale, and
// negotiation honours explicit choices over Accept-Language.
package i18n

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"
)

var SourceLocale = language.English

// PseudoLocale is derived from the source locale at load time: bracketed,
// accented, padded text that exposes hard-coded strings and tight layouts.
var PseudoLocale = language.MustParse("en-x-pseudo")

// Keys under this prefix hold Go time layouts, not translatable text.
const FormatKeyPrefix = "format."

const DateLayoutKey = "format.date"

type Args map[string]any

// PluralKey is the Args key whose numeric value selects the plural form.
const PluralKey = "count"

type msg struct {
	forms map[string]string
}

var pluralForms = map[string]bool{"zero": true, "one": true, "two": true, "few": true, "many": true, "other": true}

// pluralProxy maps languages CLDR (and so go-i18n) has no plural rule for to a
// private-use tag of a language with the same rule. Maithili counts like Hindi.
var pluralProxy = map[string]string{"mai": "hi-x-mai"}

type Bundle struct {
	tags    []language.Tag
	matcher language.Matcher
	bundle  *goi18n.Bundle
	pseudo  *goi18n.Bundle
	// proxied holds one bundle per language in pluralProxy, so its messages
	// never compete with the language whose plural rule it borrows.
	proxied map[language.Tag]*goi18n.Bundle
	raw     map[language.Tag]map[string]msg
}

func Load(fsys fs.FS) (*Bundle, error) {
	files, err := fs.Glob(fsys, "*.json")
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("i18n: no locale files found")
	}

	bundle := goi18n.NewBundle(SourceLocale)
	bundle.RegisterUnmarshalFunc("json", json.Unmarshal)
	raw := map[language.Tag]map[string]msg{}
	var problems []Problem
	for _, name := range files {
		code := strings.TrimSuffix(path.Base(name), ".json")
		tag, err := language.Parse(code)
		if err != nil {
			return nil, fmt.Errorf("i18n: %s: bad locale code %q: %w", name, code, err)
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		keys, msgs, err := parseLocaleFile(data)
		if err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", name, err)
		}
		if !sort.StringsAreSorted(keys) {
			problems = append(problems, Problem{Locale: code, Message: "keys are not sorted"})
		}
		raw[tag] = msgs
		if _, ok := pluralProxy[tag.String()]; ok {
			continue
		}
		if _, err := bundle.ParseMessageFileBytes(data, name); err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", name, err)
		}
	}
	if _, ok := raw[SourceLocale]; !ok {
		return nil, fmt.Errorf("i18n: source locale %s.json is missing", SourceLocale)
	}
	problems = append(problems, Validate(raw)...)
	if len(problems) > 0 {
		return nil, ProblemsError(problems)
	}

	pseudoMsgs := pseudoLocalize(raw[SourceLocale])
	pseudo := goi18n.NewBundle(SourceLocale)
	if err := pseudo.AddMessages(SourceLocale, toMessages(pseudoMsgs)...); err != nil {
		return nil, fmt.Errorf("i18n: pseudo: %w", err)
	}
	raw[PseudoLocale] = pseudoMsgs

	proxied := map[language.Tag]*goi18n.Bundle{}
	for tag, msgs := range raw {
		proxy, ok := pluralProxy[tag.String()]
		if !ok {
			continue
		}
		pb := goi18n.NewBundle(SourceLocale)
		if err := pb.AddMessages(SourceLocale, toMessages(raw[SourceLocale])...); err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", tag, err)
		}
		if err := pb.AddMessages(language.MustParse(proxy), toMessages(msgs)...); err != nil {
			return nil, fmt.Errorf("i18n: %s: %w", tag, err)
		}
		proxied[tag] = pb
	}

	b := &Bundle{bundle: bundle, pseudo: pseudo, proxied: proxied, raw: raw}
	b.tags = append(b.tags, SourceLocale)
	var rest []language.Tag
	for tag := range raw {
		if tag != SourceLocale {
			rest = append(rest, tag)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].String() < rest[j].String() })
	b.tags = append(b.tags, rest...)
	b.matcher = language.NewMatcher(b.tags)
	return b, nil
}

func toMessages(msgs map[string]msg) []*goi18n.Message {
	out := make([]*goi18n.Message, 0, len(msgs))
	for id, m := range msgs {
		out = append(out, &goi18n.Message{
			ID: id, Zero: m.forms["zero"], One: m.forms["one"], Two: m.forms["two"],
			Few: m.forms["few"], Many: m.forms["many"], Other: m.forms["other"],
		})
	}
	return out
}

func (b *Bundle) Tags() []language.Tag {
	out := make([]language.Tag, len(b.tags))
	copy(out, b.tags)
	return out
}

func (b *Bundle) Keys() []string {
	keys := make([]string, 0, len(b.raw[SourceLocale]))
	for k := range b.raw[SourceLocale] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Match picks the best supported locale from ordered preferences, each a
// tag or an Accept-Language list. An exact or high-confidence match for an
// earlier preference wins over any match for a later one; the exact check
// is what lets private-use tags like en-x-pseudo be chosen at all.
func (b *Bundle) Match(prefs ...string) language.Tag {
	var wanted []language.Tag
	for _, p := range prefs {
		if strings.TrimSpace(p) == "" {
			continue
		}
		tags, _, err := language.ParseAcceptLanguage(p)
		if err != nil {
			continue
		}
		wanted = append(wanted, tags...)
	}
	if len(wanted) == 0 {
		return SourceLocale
	}
	for _, want := range wanted {
		if _, ok := b.raw[want]; ok {
			return want
		}
		if _, idx, conf := b.matcher.Match(want); conf >= language.High {
			return b.tags[idx]
		}
	}
	_, idx, conf := b.matcher.Match(wanted...)
	if conf == language.No {
		return SourceLocale
	}
	return b.tags[idx]
}

func (b *Bundle) Localizer(tag language.Tag) *Localizer {
	if _, ok := b.raw[tag]; !ok {
		tag = SourceLocale
	}
	var loc *goi18n.Localizer
	switch {
	case tag == PseudoLocale:
		loc = goi18n.NewLocalizer(b.pseudo, SourceLocale.String())
	case b.proxied[tag] != nil:
		loc = goi18n.NewLocalizer(b.proxied[tag], pluralProxy[tag.String()])
	default:
		loc = goi18n.NewLocalizer(b.bundle, tag.String())
	}
	return &Localizer{bundle: b, tag: tag, loc: loc, printer: message.NewPrinter(tag)}
}

type Localizer struct {
	bundle  *Bundle
	tag     language.Tag
	loc     *goi18n.Localizer
	printer *message.Printer
}

func (l *Localizer) Tag() language.Tag { return l.tag }

// T renders key with args. Numbers are formatted for the locale, time.Time
// values use the locale's format.date layout, and Args["count"] selects
// the plural form. A missing key renders as ⟦key⟧.
func (l *Localizer) T(key string, args ...Args) string {
	s, _ := l.Lookup(key, args...)
	return s
}

type LookupInfo struct {
	Missing     bool
	FellBack    bool
	MissingArgs []string
}

func (l *Localizer) Lookup(key string, args ...Args) (string, LookupInfo) {
	var info LookupInfo
	data := map[string]any{}
	var pluralCount any
	for _, a := range args {
		for k, v := range a {
			if k == PluralKey {
				if num, isInt, ok := toNumber(v); ok {
					if isInt {
						pluralCount = int64(num)
					} else {
						pluralCount = strconv.FormatFloat(num, 'f', 2, 64)
					}
				}
			}
			data[k] = l.formatValue(v)
		}
	}
	out, err := l.loc.Localize(&goi18n.LocalizeConfig{MessageID: key, TemplateData: data, PluralCount: pluralCount})
	var notFound *goi18n.MessageNotFoundErr
	switch {
	case errors.As(err, &notFound) && out == "":
		info.Missing = true
		return "⟦" + key + "⟧", info
	case errors.As(err, &notFound):
		info.FellBack = true
	case err != nil:
		info.Missing = true
		return "⟦" + key + "⟧", info
	}
	if strings.Contains(out, "<no value>") {
		for _, p := range l.bundle.placeholders(key) {
			if _, ok := data[p]; !ok {
				info.MissingArgs = append(info.MissingArgs, p)
			}
		}
	}
	return out, info
}

// Layout returns the raw value of a format.* key for this locale, falling
// back to the source locale.
func (l *Localizer) Layout(key string) string {
	if m, ok := l.bundle.raw[l.tag][key]; ok {
		return m.forms["other"]
	}
	return l.bundle.raw[SourceLocale][key].forms["other"]
}

func (l *Localizer) FormatTime(layoutKey string, t time.Time) string {
	return t.Format(l.Layout(layoutKey))
}

func (l *Localizer) Money(cents int64, code string) string {
	amount := l.printer.Sprint(number.Decimal(float64(cents)/100, number.MinFractionDigits(2), number.MaxFractionDigits(2)))
	return code + "\u00a0" + amount
}

func (l *Localizer) formatValue(v any) any {
	switch x := v.(type) {
	case string:
		return x
	case time.Time:
		return x.Format(l.Layout(DateLayoutKey))
	case fmt.Stringer:
		return x.String()
	}
	if num, isInt, ok := toNumber(v); ok {
		if isInt {
			return l.printer.Sprint(number.Decimal(int64(num)))
		}
		return l.printer.Sprint(number.Decimal(num, number.MaxFractionDigits(2)))
	}
	return v
}

func (b *Bundle) placeholders(key string) []string {
	m, ok := b.raw[SourceLocale][key]
	if !ok {
		return nil
	}
	return placeholdersOf(m)
}

func parseLocaleFile(data []byte) ([]string, map[string]msg, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	if tok != json.Delim('{') {
		return nil, nil, errors.New("locale file must be a JSON object")
	}
	var keys []string
	msgs := map[string]msg{}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		key := kTok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, nil, err
		}
		m, err := parseMessageValue(val)
		if err != nil {
			return nil, nil, fmt.Errorf("key %q: %w", key, err)
		}
		if _, dup := msgs[key]; dup {
			return nil, nil, fmt.Errorf("duplicate key %q", key)
		}
		keys = append(keys, key)
		msgs[key] = m
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, err
	}
	return keys, msgs, nil
}

func parseMessageValue(val json.RawMessage) (msg, error) {
	var s string
	if err := json.Unmarshal(val, &s); err == nil {
		return msg{forms: map[string]string{"other": s}}, nil
	}
	var obj map[string]string
	if err := json.Unmarshal(val, &obj); err != nil {
		return msg{}, errors.New("value must be a string or an object of plural forms")
	}
	forms := map[string]string{}
	for form, text := range obj {
		if form == "description" {
			continue
		}
		if !pluralForms[form] {
			return msg{}, fmt.Errorf("unknown plural form %q", form)
		}
		forms[form] = text
	}
	if _, ok := forms["other"]; !ok {
		return msg{}, errors.New("plural message has no \"other\" form")
	}
	return msg{forms: forms}, nil
}
