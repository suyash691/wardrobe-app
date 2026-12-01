package i18n

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"

	"github.com/susaluj/wardrobe/locales"
)

func fsys(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

const enOK = `{
  "format.date": "2 Jan 2006",
  "greet": "Hello {{.name}}",
  "items": {"one": "{{.count}} item", "other": "{{.count}} items"},
  "price": "Costs {{.amount}}"
}`

const deOK = `{
  "format.date": "02.01.2006",
  "greet": "Hallo {{.name}}",
  "items": {"description": "count of items", "one": "{{.count}} Teil", "other": "{{.count}} Teile"},
  "price": "Kostet {{.amount}}"
}`

const ruOK = `{
  "format.date": "02.01.2006",
  "greet": "Привет {{.name}}",
  "items": {"one": "{{.count}} вещь", "few": "{{.count}} вещи", "many": "{{.count}} вещей", "other": "{{.count}} вещи"},
  "price": "Стоит {{.amount}}"
}`

func mustLoad(t *testing.T, files map[string]string) *Bundle {
	t.Helper()
	b, err := Load(fsys(files))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return b
}

func TestLoad_shippedLocales(t *testing.T) {
	b, err := Load(locales.FS)
	if err != nil {
		t.Fatalf("shipped locales do not load: %v", err)
	}
	if len(b.Keys()) == 0 {
		t.Fatal("no keys")
	}
	tags := b.Tags()
	if tags[0] != SourceLocale {
		t.Errorf("first tag = %v, want source", tags[0])
	}
	found := false
	for _, tag := range tags {
		if tag == PseudoLocale {
			found = true
		}
	}
	if !found {
		t.Error("pseudo locale not generated")
	}
	for _, tag := range tags {
		loc := b.Localizer(tag)
		for _, n := range []int{0, 1, 2, 5, 9, 11} {
			if got := loc.T("items.count", Args{PluralKey: n}); strings.Contains(got, "⟦") || !strings.Contains(got, strconv.Itoa(n)) {
				t.Errorf("%s items.count(%d) = %q", tag, n, got)
			}
		}
	}
}

func TestLoad_pluralProxy(t *testing.T) {
	b, err := Load(fstest.MapFS{
		"en.json":  {Data: []byte(`{"format.date":"2006","n":{"one":"{{.count}} thing","other":"{{.count}} things"}}`)},
		"hi.json":  {Data: []byte(`{"format.date":"2006","n":{"one":"{{.count}} चीज़","other":"{{.count}} चीज़ें"}}`)},
		"mai.json": {Data: []byte(`{"format.date":"2006","n":{"one":"{{.count}} टा","other":"{{.count}} टा सभ"}}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	mai := language.MustParse("mai")
	loc := b.Localizer(mai)
	if loc.Tag() != mai {
		t.Errorf("tag = %v", loc.Tag())
	}
	if got := loc.T("n", Args{PluralKey: 1}); got != "1 टा" {
		t.Errorf("one = %q", got)
	}
	if got := loc.T("n", Args{PluralKey: 3}); got != "3 टा सभ" {
		t.Errorf("other = %q", got)
	}
	if got := b.Localizer(language.Hindi).T("n", Args{PluralKey: 3}); got != "3 चीज़ें" {
		t.Errorf("hindi unaffected = %q", got)
	}
}

func TestLoad_errors(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"no files":        {map[string]string{}, "no locale files"},
		"no source":       {map[string]string{"de.json": deOK}, "source locale en.json is missing"},
		"bad code":        {map[string]string{"en.json": enOK, "!!.json": deOK}, "bad locale code"},
		"not object":      {map[string]string{"en.json": `[1]`}, "must be a JSON object"},
		"bad value":       {map[string]string{"en.json": `{"a": 1}`}, "string or an object"},
		"bad form":        {map[string]string{"en.json": `{"a": {"lots": "x", "other": "y"}}`}, "unknown plural form"},
		"no other form":   {map[string]string{"en.json": `{"a": {"one": "x"}}`}, `no "other" form`},
		"invalid json":    {map[string]string{"en.json": `{"a": `}, "EOF"},
		"truncated":       {map[string]string{"en.json": `{"a": "x"`}, "EOF"},
		"duplicate key":   {map[string]string{"en.json": `{"a": "x", "a": "y"}`}, "duplicate key"},
		"unsorted":        {map[string]string{"en.json": `{"format.date": "x", "b": "1", "a": "2"}`}, "keys are not sorted"},
		"missing format":  {map[string]string{"en.json": `{"a": "x"}`}, "format.date: reserved key missing"},
		"bad template":    {map[string]string{"en.json": `{"a": "{{.x", "format.date": "x"}`}, "en: a: form other"},
		"de missing key":  {map[string]string{"en.json": enOK, "de.json": `{"format.date": "x", "greet": "Hallo {{.name}}", "price": "x {{.amount}}"}`}, "de: items: missing translation"},
		"de extra key":    {map[string]string{"en.json": enOK, "de.json": deOK[:len(deOK)-2] + `, "zzz": "x"}`}, "de: zzz: key not in source locale"},
		"de placeholder":  {map[string]string{"en.json": enOK, "de.json": strings.Replace(deOK, "{{.name}}", "{{.nom}}", 1)}, "placeholders [nom] do not match source [name]"},
		"de bad template": {map[string]string{"en.json": enOK, "de.json": strings.Replace(deOK, "Hallo {{.name}}", "Hallo {{.name", 1)}, "de: greet: form other"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(fsys(tc.files))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestLoad_validateReportsAllProblemsSorted(t *testing.T) {
	_, err := Load(fsys(map[string]string{
		"en.json": enOK,
		"de.json": `{"format.date": "x", "greet": "Hallo {{.nom}}", "zzz": "x"}`,
	}))
	pe, ok := err.(ProblemsError)
	if !ok {
		t.Fatalf("want ProblemsError, got %T: %v", err, err)
	}
	if len(pe) != 4 {
		t.Fatalf("want 4 problems, got %d: %v", len(pe), pe)
	}
	if pe[0].Key != "greet" || pe[1].Key != "items" || pe[2].Key != "price" || pe[3].Key != "zzz" {
		t.Errorf("not sorted by key: %v", pe)
	}
	if (Problem{Locale: "de", Message: "m"}).String() != "de: m" {
		t.Error("Problem.String without key")
	}
}

func TestValidate_noSource(t *testing.T) {
	p := Validate(map[language.Tag]map[string]msg{language.German: {}})
	if len(p) != 1 || p[0].Message != "source locale missing" {
		t.Errorf("got %v", p)
	}
}

func TestMatch(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK, "de.json": deOK})
	cases := []struct {
		name  string
		prefs []string
		want  language.Tag
	}{
		{"none", nil, SourceLocale},
		{"empty strings", []string{"", "  "}, SourceLocale},
		{"garbage", []string{"!!!"}, SourceLocale},
		{"exact de", []string{"de"}, language.German},
		{"regional de", []string{"de-AT"}, language.German},
		{"accept-language list", []string{"fr, de;q=0.8, en;q=0.5"}, language.German},
		{"first pref wins", []string{"de", "en"}, language.German},
		{"skip empty then de", []string{"", "de"}, language.German},
		{"unsupported falls to en", []string{"ja"}, SourceLocale},
		{"pseudo", []string{"en-x-pseudo"}, PseudoLocale},
		{"plain en not pseudo", []string{"en-GB"}, SourceLocale},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := b.Match(tc.prefs...); got != tc.want {
				t.Errorf("Match(%v) = %v, want %v", tc.prefs, got, tc.want)
			}
		})
	}
}

func TestLocalizer_T(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK, "de.json": deOK, "ru.json": ruOK})
	en, de, ru := b.Localizer(language.English), b.Localizer(language.German), b.Localizer(language.Russian)
	d := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		loc  *Localizer
		key  string
		args Args
		want string
	}{
		{en, "greet", Args{"name": "Ana"}, "Hello Ana"},
		{de, "greet", Args{"name": "Ana"}, "Hallo Ana"},
		{en, "items", Args{"count": 1}, "1 item"},
		{en, "items", Args{"count": 0}, "0 items"},
		{en, "items", Args{"count": 1200}, "1,200 items"},
		{en, "items", Args{"count": 1.5}, "1.5 items"},
		{de, "items", Args{"count": 1}, "1 Teil"},
		{de, "items", Args{"count": 1200}, "1.200 Teile"},
		{ru, "items", Args{"count": 1}, "1 вещь"},
		{ru, "items", Args{"count": 3}, "3 вещи"},
		{ru, "items", Args{"count": 11}, "11 вещей"},
		{en, "items", nil, "<no value> items"},
		{en, "items", Args{"count": "many"}, "many items"},
		{en, "price", Args{"amount": 3.14159}, "Costs 3.14"},
		{de, "price", Args{"amount": 2.5}, "Kostet 2,5"},
		{en, "price", Args{"amount": uint64(42)}, "Costs 42"},
		{en, "price", Args{"amount": int8(7)}, "Costs 7"},
		{en, "price", Args{"amount": float32(2)}, "Costs 2"},
		{en, "price", Args{"amount": 90 * time.Second}, "Costs 1m30s"},
		{en, "price", Args{"amount": true}, "Costs true"},
		{en, "price", Args{"amount": d}, "Costs 9 Mar 2026"},
		{de, "price", Args{"amount": d}, "Kostet 09.03.2026"},
	}
	for _, tc := range cases {
		if got := tc.loc.T(tc.key, tc.args); got != tc.want {
			t.Errorf("%s %s %v = %q, want %q", tc.loc.Tag(), tc.key, tc.args, got, tc.want)
		}
	}
	if got := en.T("greet", Args{"name": "A"}, Args{"name": "B"}); got != "Hello B" {
		t.Errorf("merge = %q", got)
	}
	if got := de.FormatTime("format.date", d); got != "09.03.2026" {
		t.Errorf("FormatTime = %q", got)
	}
	if got := de.Layout("nope"); got != "" {
		t.Errorf("Layout unknown = %q", got)
	}
	if got := en.Money(123456, "EUR"); got != "EUR\u00a01,234.56" {
		t.Errorf("Money en = %q", got)
	}
	if got := de.Money(1050, "EUR"); got != "EUR\u00a010,50" {
		t.Errorf("Money de = %q", got)
	}
}

func TestLocalizer_fallbacks(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK})
	loc := b.Localizer(language.Japanese)
	if loc.Tag() != SourceLocale {
		t.Errorf("unsupported tag gave %v", loc.Tag())
	}
	got, info := loc.Lookup("nope")
	if got != "⟦nope⟧" || !info.Missing {
		t.Errorf("missing key: %q %+v", got, info)
	}
	got, info = loc.Lookup("greet")
	if got != "Hello <no value>" || len(info.MissingArgs) != 1 || info.MissingArgs[0] != "name" {
		t.Errorf("missing arg: %q %+v", got, info)
	}
	got, info = loc.Lookup("greet", Args{"name": "x"})
	if got != "Hello x" || info.Missing || info.FellBack || len(info.MissingArgs) != 0 {
		t.Errorf("ok lookup: %q %+v", got, info)
	}
}

func TestLocalizer_fellBackToSource(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK, "de.json": deOK})
	if err := b.bundle.AddMessages(SourceLocale, toMessages(map[string]msg{"only_en": {forms: map[string]string{"other": "Only English"}}})...); err != nil {
		t.Fatal(err)
	}
	got, info := b.Localizer(language.German).Lookup("only_en")
	if got != "Only English" || !info.FellBack || info.Missing {
		t.Errorf("fallback: %q %+v", got, info)
	}
}

func TestLocalizer_templateError(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK})
	if err := b.bundle.AddMessages(SourceLocale, &goi18n.Message{ID: "bad", Other: "{{.x.y}}"}); err != nil {
		t.Fatal(err)
	}
	got, info := b.Localizer(SourceLocale).Lookup("bad", Args{"x": "str"})
	if got != "⟦bad⟧" || !info.Missing {
		t.Errorf("template error: %q %+v", got, info)
	}
}

func TestPseudoLocale(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK})
	xx := b.Localizer(PseudoLocale)

	got := xx.T("greet", Args{"name": "Ana"})
	if !strings.HasPrefix(got, "[") || !strings.HasSuffix(got, "]") || !strings.Contains(got, "Ana") || strings.Contains(got, "Hello") || !strings.Contains(got, "~") {
		t.Errorf("pseudo greet = %q", got)
	}
	if got := xx.T("items", Args{"count": 1200}); !strings.Contains(got, "1,200") || strings.Contains(got, "items") {
		t.Errorf("pseudo plural = %q", got)
	}
	if got := xx.T("items", Args{"count": 1}); strings.Contains(got, "item") {
		t.Errorf("pseudo one = %q", got)
	}
	if b.raw[PseudoLocale][DateLayoutKey].forms["other"] != "2 Jan 2006" {
		t.Error("format key was pseudo-localized")
	}
	for _, k := range b.Keys() {
		if _, ok := b.raw[PseudoLocale][k]; !ok {
			t.Errorf("pseudo missing key %s", k)
		}
	}
	if got := pseudoText("ab1 Z {{.x}} {{- .y -}}"); !strings.Contains(got, "{{.x}}") || !strings.Contains(got, "{{- .y -}}") || strings.ContainsAny(got, "abZ") || !strings.Contains(got, "1 ") {
		t.Errorf("pseudoText = %q", got)
	}
}

func TestMiddleware(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK, "de.json": deOK})
	household := language.German
	resolverLang := ""
	h := b.Middleware(func() language.Tag { return household }, func(*http.Request) string { return resolverLang })(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(T(r.Context(), "greet", Args{"name": "Z"}) + "|" + Tag(r.Context()).String()))
		}),
	)

	cases := []struct {
		name     string
		query    string
		cookie   string
		accept   string
		resolver string
		want     string
		wantLang string
	}{
		{"household default", "", "", "", "", "Hallo Z|de", "de"},
		{"accept beats household", "", "", "en-US", "", "Hello Z|en", "en"},
		{"cookie beats accept", "", "de", "en", "", "Hallo Z|de", "de"},
		{"resolver beats cookie", "", "de", "de", "en", "Hello Z|en", "en"},
		{"query beats everything", "?lang=en-x-pseudo", "de", "de", "de", "", "en-x-pseudo"},
		{"garbage query ignored", "?lang=%%%", "", "en", "", "Hello Z|en", "en"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolverLang = tc.resolver
			req := httptest.NewRequest(http.MethodGet, "/"+tc.query, nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: CookieName, Value: tc.cookie})
			}
			if tc.accept != "" {
				req.Header.Set("Accept-Language", tc.accept)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if tc.want != "" && rec.Body.String() != tc.want {
				t.Errorf("body = %q, want %q", rec.Body.String(), tc.want)
			}
			if got := rec.Header().Get("Content-Language"); got != tc.wantLang {
				t.Errorf("Content-Language = %q, want %q", got, tc.wantLang)
			}
			if tc.wantLang == "en-x-pseudo" && !strings.HasPrefix(rec.Body.String(), "[") {
				t.Errorf("pseudo body = %q", rec.Body.String())
			}
		})
	}
}

func TestMiddleware_nilHooks(t *testing.T) {
	b := mustLoad(t, map[string]string{"en.json": enOK})
	h := b.Middleware(nil, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(Tag(r.Context()).String()))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != "en" {
		t.Errorf("body = %q", rec.Body.String())
	}
}

func TestContextHelpers_withoutLocalizer(t *testing.T) {
	ctx := context.Background()
	if FromContext(ctx) != nil {
		t.Error("expected nil localizer")
	}
	if got := T(ctx, "k"); got != "⟦k⟧" {
		t.Errorf("T without localizer = %q", got)
	}
	if Tag(ctx) != SourceLocale {
		t.Error("Tag without localizer should be source")
	}
}

func TestToNumber(t *testing.T) {
	if _, isInt, _ := toNumber(uint64(1 << 63)); isInt {
		t.Error("uint64 above MaxInt64 reported as int")
	}
	if _, isInt, _ := toNumber(1e16); isInt {
		t.Error("huge float reported as int")
	}
	for _, v := range []any{int16(1), int32(1), int64(1), uint(1), uint8(1), uint16(1), uint32(1)} {
		if _, isInt, ok := toNumber(v); !ok || !isInt {
			t.Errorf("%T not recognised as int", v)
		}
	}
	if _, _, ok := toNumber("x"); ok {
		t.Error("string recognised as number")
	}
}
