package http

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/items"
)

const unwornMonths = 6

// today is the household's calendar date, so a wear logged late at night
// lands on the right day.
func (s *Server) today() time.Time {
	now := s.deps.Clock.Now().In(s.location())
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

//i18n:keys flash.worn flash.worn_already flash.wear_removed flash.error.future_date flash.error.date flash.status_updated
func (s *Server) handleWear(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	today := s.today()
	worn := today
	if d := strings.TrimSpace(r.PostFormValue("date")); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			s.setFlash(w, "flash.error.date")
			http.Redirect(w, r, backTo(r, "/items/"+strconv.FormatInt(it.ID, 10)), http.StatusSeeOther)
			return
		}
		worn = t
	}
	added, err := s.deps.Items.LogWear(r.Context(), it.ID, currentUser(r.Context()).ID, worn, today)
	switch {
	case errors.Is(err, items.ErrFutureDate):
		s.setFlash(w, "flash.error.future_date")
	case err != nil:
		s.serverError(w, r, err)
		return
	case added:
		s.record(r, "wear", "item", it.ID, it.Name)
		s.setFlash(w, "flash.worn")
	default:
		s.setFlash(w, "flash.worn_already")
	}
	http.Redirect(w, r, backTo(r, "/items/"+strconv.FormatInt(it.ID, 10)), http.StatusSeeOther)
}

func (s *Server) handleWearDelete(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	wid, err := strconv.ParseInt(chi.URLParam(r, "wid"), 10, 64)
	if err != nil {
		s.handleNotFound(w, r)
		return
	}
	err = s.deps.Items.DeleteWear(r.Context(), it.ID, wid)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.wear_removed")
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func (s *Server) handleBulkStatus(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	for _, v := range r.PostForm["ids"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	status := r.PostFormValue("status")
	if !contains(items.Statuses, status) {
		s.handleNotFound(w, r)
		return
	}
	n, err := s.deps.Items.SetStatus(r.Context(), ids, status)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if n > 0 {
		s.record(r, "status", "item", 0, status+" ×"+strconv.FormatInt(n, 10))
	}
	s.setFlash(w, "flash.status_updated")
	http.Redirect(w, r, backTo(r, "/items"), http.StatusSeeOther)
}

// backTo honours a same-origin "return" form field so quick actions land
// the user where they started.
func backTo(r *http.Request, fallback string) string {
	ret := r.PostFormValue("return")
	if ret == "" {
		return fallback
	}
	u, err := url.Parse(ret)
	if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return fallback
	}
	return u.String()
}

type laundryData struct {
	Items   []items.Item
	Lookups lookups
}

func (s *Server) handleLaundry(w http.ResponseWriter, r *http.Request) {
	list, _, err := s.deps.Items.List(r.Context(), items.Filter{Status: "laundry", Sort: "name", Limit: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "laundry", laundryData{Items: list, Lookups: l})
}

type homeData struct {
	Summary      *items.Summary
	Lookups      lookups
	Currency     string
	UnwornMonths int
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	today := s.today()
	sum, err := s.deps.Items.Summary(r.Context(), today.AddDate(0, -unwornMonths, 0), today)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "home", homeData{Summary: sum, Lookups: l, Currency: s.currency(), UnwornMonths: unwornMonths})
}
