package i18n

import (
	"context"
	"net/http"

	"golang.org/x/text/language"
)

type ctxKey struct{}

// CookieName stores an explicit language choice for visitors without an
// account (the setup wizard and login page). Once logged in, the profile
// setting is consulted first via the Resolver hook.
const CookieName = "lang"

// QueryParam lets a link force a locale, e.g. ?lang=en-x-pseudo for QA.
const QueryParam = "lang"

// Resolver returns a locale preference for the request, or "" when it has
// none. Phase 1 plugs the logged-in user's profile language in here.
type Resolver func(r *http.Request) string

// Middleware negotiates the request locale and stores a Localizer in the
// context. Order of preference: query parameter, resolver (user profile),
// cookie, Accept-Language header, household default, then source locale.
// It also sets Content-Language so caches and assistive tech see the choice.
func (b *Bundle) Middleware(householdDefault func() language.Tag, resolver Resolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			prefs := make([]string, 0, 5)
			prefs = append(prefs, r.URL.Query().Get(QueryParam))
			if resolver != nil {
				prefs = append(prefs, resolver(r))
			}
			if c, err := r.Cookie(CookieName); err == nil {
				prefs = append(prefs, c.Value)
			}
			prefs = append(prefs, r.Header.Get("Accept-Language"))
			if householdDefault != nil {
				prefs = append(prefs, householdDefault().String())
			}
			tag := b.Match(prefs...)
			loc := b.Localizer(tag)
			w.Header().Set("Content-Language", tag.String())
			next.ServeHTTP(w, r.WithContext(WithLocalizer(r.Context(), loc)))
		})
	}
}

func WithLocalizer(ctx context.Context, loc *Localizer) context.Context {
	return context.WithValue(ctx, ctxKey{}, loc)
}

// FromContext returns the request's Localizer, or nil when the middleware
// did not run. Callers should go through T, which handles nil.
func FromContext(ctx context.Context) *Localizer {
	loc, _ := ctx.Value(ctxKey{}).(*Localizer)
	return loc
}

// T renders key in the request's locale. Without a Localizer in ctx it
// renders the bracketed key so the omission is visible rather than a panic.
func T(ctx context.Context, key string, args ...Args) string {
	loc := FromContext(ctx)
	if loc == nil {
		return "⟦" + key + "⟧"
	}
	return loc.T(key, args...)
}

// Tag returns the negotiated locale for ctx, or the source locale.
func Tag(ctx context.Context) language.Tag {
	if loc := FromContext(ctx); loc != nil {
		return loc.Tag()
	}
	return SourceLocale
}
