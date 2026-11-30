package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/items"
)

// The JSON API is read-mostly for scripts and home automation: list and
// read items, log wears, flip status. It authenticates with
// "Authorization: Bearer wt_..." tokens from /account/security and never
// uses cookies, so CSRF does not apply.

type apiError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func apiJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// apiFail answers with a stable machine code (the key's last segment) and a
// message in the caller's Accept-Language.
//
//i18n:keys api.error.server api.error.not_found api.error.no_token api.error.bad_token api.error.date_format api.error.date_future api.error.status
func (s *Server) apiFail(w http.ResponseWriter, r *http.Request, status int, key string, args ...map[string]any) {
	loc := s.deps.Bundle.Localizer(s.deps.Bundle.Match("", r.Header.Get("Accept-Language"), s.householdLocale().String()))
	var a map[string]any
	if len(args) > 0 {
		a = args[0]
	}
	apiJSON(w, status, apiError{Error: key[strings.LastIndex(key, ".")+1:], Message: loc.T(key, a)})
}

func (s *Server) apiAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			w.Header().Set("WWW-Authenticate", `Bearer realm="wardrobe"`)
			s.apiFail(w, r, http.StatusUnauthorized, "api.error.no_token")
			return
		}
		u, err := s.deps.Auth.AuthenticateAPI(r.Context(), strings.TrimPrefix(h, "Bearer "))
		switch {
		case errors.Is(err, auth.ErrNotFound), errors.Is(err, auth.ErrInactive):
			s.apiFail(w, r, http.StatusUnauthorized, "api.error.bad_token")
			return
		case err != nil:
			s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUser, u)))
	})
}

type apiItem struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	CategoryID  int64     `json:"category_id"`
	OwnerID     *int64    `json:"owner_id"`
	Brand       string    `json:"brand,omitempty"`
	Size        string    `json:"size,omitempty"`
	Colors      []string  `json:"colors"`
	Seasons     []string  `json:"seasons"`
	Status      string    `json:"status"`
	Condition   string    `json:"condition"`
	Quantity    int       `json:"quantity"`
	PriceCents  *int64    `json:"price_cents"`
	LocationID  *int64    `json:"location_id"`
	Tags        []string  `json:"tags"`
	WearCount   int       `json:"wear_count"`
	LastWorn    *string   `json:"last_worn"`
	CostPerWear *int64    `json:"cost_per_wear_cents"`
	PhotoURL    string    `json:"photo_url,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Server) toAPI(r *http.Request, it items.Item, catKey map[int64]string) apiItem {
	a := apiItem{ID: it.ID, Name: it.Name, Category: catKey[it.CategoryID], CategoryID: it.CategoryID, OwnerID: it.OwnerID, Brand: it.Brand, Size: it.Size,
		Colors: nonNil(it.Colors), Seasons: nonNil(it.Seasons), Status: it.Status, Condition: it.Condition, Quantity: it.Quantity, PriceCents: it.PriceCents,
		LocationID: it.LocationID, Tags: nonNil(it.Tags), WearCount: it.WearCount, CostPerWear: it.CostPerWear(), UpdatedAt: it.UpdatedAt, CreatedAt: it.CreatedAt}
	if it.LastWorn != nil {
		d := it.LastWorn.Format("2006-01-02")
		a.LastWorn = &d
	}
	if it.CoverPhotoID != nil {
		a.PhotoURL = s.absoluteURL(r, "/photos/"+strconv.FormatInt(*it.CoverPhotoID, 10))
	}
	return a
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func (s *Server) categoryKeys(r *http.Request) (map[int64]string, error) {
	cats, err := s.deps.Items.Categories(r.Context())
	if err != nil {
		return nil, err
	}
	m := map[int64]string{}
	for _, c := range cats {
		m[c.ID] = strings.TrimPrefix(c.Key, "category.")
	}
	return m, nil
}

func (s *Server) apiItems(w http.ResponseWriter, r *http.Request) {
	f, page, _ := parseFilter(r.URL.Query(), s.today())
	f.Limit = 200
	f.Offset = (page - 1) * 200
	list, total, err := s.deps.Items.List(r.Context(), f)
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	cats, err := s.categoryKeys(r)
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	out := make([]apiItem, 0, len(list))
	for _, it := range list {
		out = append(out, s.toAPI(r, it, cats))
	}
	apiJSON(w, http.StatusOK, map[string]any{"items": out, "total": total, "page": page})
}

func (s *Server) apiItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	}
	it, err := s.deps.Items.Get(r.Context(), id)
	if errors.Is(err, items.ErrNotFound) {
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	}
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	cats, err := s.categoryKeys(r)
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	apiJSON(w, http.StatusOK, s.toAPI(r, *it, cats))
}

func (s *Server) apiWear(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	}
	var body struct {
		Date string `json:"date"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	}
	today := s.today()
	worn := today
	if body.Date != "" {
		t, err := time.Parse("2006-01-02", body.Date)
		if err != nil {
			s.apiFail(w, r, http.StatusBadRequest, "api.error.date_format")
			return
		}
		worn = t
	}
	added, err := s.deps.Items.LogWear(r.Context(), id, currentUser(r.Context()).ID, worn, today)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	case errors.Is(err, items.ErrFutureDate):
		s.apiFail(w, r, http.StatusBadRequest, "api.error.date_future")
		return
	case err != nil:
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	if added {
		s.record(r, "wear", "item", id, "api")
	}
	apiJSON(w, http.StatusOK, map[string]any{"added": added, "date": worn.Format("2006-01-02")})
}

func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || !contains(items.Statuses, body.Status) {
		s.apiFail(w, r, http.StatusBadRequest, "api.error.status", map[string]any{"statuses": strings.Join(items.Statuses, ", ")})
		return
	}
	n, err := s.deps.Items.SetStatus(r.Context(), []int64{id}, body.Status)
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	if n == 0 {
		s.apiFail(w, r, http.StatusNotFound, "api.error.not_found")
		return
	}
	s.record(r, "status", "item", id, body.Status)
	apiJSON(w, http.StatusOK, map[string]any{"id": id, "status": body.Status})
}

func (s *Server) apiSummary(w http.ResponseWriter, r *http.Request) {
	today := s.today()
	sum, err := s.deps.Items.Summary(r.Context(), today.AddDate(0, -unwornMonths, 0), today)
	if err != nil {
		s.apiFail(w, r, http.StatusInternalServerError, "api.error.server")
		return
	}
	apiJSON(w, http.StatusOK, map[string]any{
		"items": sum.Items, "value_cents": sum.ValueCents, "in_laundry": sum.InLaundry, "unworn": sum.Unworn, "worn_last_7_days": sum.WornLast7Days,
	})
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	apiJSON(w, http.StatusOK, map[string]any{"id": u.ID, "name": u.Name, "email": u.Email, "role": u.Role})
}
