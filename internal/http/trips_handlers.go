package http

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/packing"
)

func tripPath(id int64) string { return "/trips/" + strconv.FormatInt(id, 10) }

type tripsData struct {
	Open     []packing.Trip
	Archived []packing.Trip
	Form     form
	Lookups  lookups
}

//i18n:keys flash.trip_created flash.trip_deleted flash.trip_archived flash.trip_unarchived flash.trip_items_added flash.trip_item_removed form.error.dates
func (s *Server) tripsPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	open, err := s.deps.Trips.List(r.Context(), false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	arch, err := s.deps.Trips.List(r.Context(), true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "trips", tripsData{Open: open, Archived: arch, Form: f, Lookups: l})
}

func (s *Server) handleTrips(w http.ResponseWriter, r *http.Request) {
	s.tripsPage(w, r, http.StatusOK, form{Values: map[string]string{}, Errors: map[string]string{}})
}

func (s *Server) parseTripForm(r *http.Request, t *packing.Trip) form {
	f := newForm(r, "name", "starts_on", "ends_on", "location_id", "notes")
	requireFields(&f, "name")
	t.Name, t.Notes = f.Value("name"), f.Value("notes")
	var ok bool
	if t.StartsOn, ok = parseDate(f.Value("starts_on")); !ok {
		f.fail("starts_on", "form.error.date")
	}
	if t.EndsOn, ok = parseDate(f.Value("ends_on")); !ok {
		f.fail("ends_on", "form.error.date")
	}
	if t.StartsOn != nil && t.EndsOn != nil && t.EndsOn.Before(*t.StartsOn) {
		f.fail("ends_on", "form.error.dates")
	}
	t.LocationID = nil
	if id, err := strconv.ParseInt(f.Value("location_id"), 10, 64); err == nil && id > 0 {
		t.LocationID = &id
	}
	return f
}

func (s *Server) handleTripCreate(w http.ResponseWriter, r *http.Request) {
	t := &packing.Trip{CreatedBy: currentUser(r.Context()).ID}
	f := s.parseTripForm(r, t)
	if !f.HasErrors() {
		if err := s.deps.Trips.Create(r.Context(), t); err != nil {
			if errors.Is(err, packing.ErrInvalidInput) {
				f.fail("name", "form.error.required")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.tripsPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.record(r, "create", "trip", t.ID, t.Name)
	s.setFlash(w, "flash.trip_created")
	http.Redirect(w, r, tripPath(t.ID), http.StatusSeeOther)
}

func (s *Server) loadTrip(w http.ResponseWriter, r *http.Request) (*packing.Trip, bool) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return nil, false
	}
	t, err := s.deps.Trips.Get(r.Context(), id)
	if errors.Is(err, packing.ErrNotFound) {
		s.handleNotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return t, true
}

type tripRow struct {
	packing.Entry
	Item items.Item
}

type tripData struct {
	Trip      *packing.Trip
	Rows      []tripRow
	Available []items.Item
	Form      form
	Lookups   lookups
	Today     string
}

func (s *Server) tripPage(w http.ResponseWriter, r *http.Request, status int, t *packing.Trip, f form) {
	ctx := r.Context()
	entries, err := s.deps.Trips.Entries(ctx, t.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	on := map[int64]bool{}
	var rows []tripRow
	for _, e := range entries {
		it, err := s.deps.Items.Get(ctx, e.ItemID)
		if errors.Is(err, items.ErrNotFound) {
			continue
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		on[e.ItemID] = true
		rows = append(rows, tripRow{Entry: e, Item: *it})
	}
	all, _, err := s.deps.Items.List(ctx, items.Filter{Sort: "name", Limit: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var avail []items.Item
	for _, it := range all {
		if !on[it.ID] && it.Status == "active" {
			avail = append(avail, it)
		}
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "trip", tripData{Trip: t, Rows: rows, Available: avail, Form: f, Lookups: l, Today: s.today().Format("2006-01-02")})
}

func tripToForm(t *packing.Trip) form {
	f := form{Values: map[string]string{"name": t.Name, "notes": t.Notes}, Errors: map[string]string{}}
	if t.StartsOn != nil {
		f.Values["starts_on"] = t.StartsOn.Format("2006-01-02")
	}
	if t.EndsOn != nil {
		f.Values["ends_on"] = t.EndsOn.Format("2006-01-02")
	}
	if t.LocationID != nil {
		f.Values["location_id"] = strconv.FormatInt(*t.LocationID, 10)
	}
	return f
}

func (s *Server) handleTrip(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	s.tripPage(w, r, http.StatusOK, t, tripToForm(t))
}

func (s *Server) handleTripUpdate(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	f := s.parseTripForm(r, t)
	if !f.HasErrors() {
		if err := s.deps.Trips.Update(r.Context(), t); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.tripPage(w, r, http.StatusUnprocessableEntity, t, f)
		return
	}
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, tripPath(t.ID), http.StatusSeeOther)
}

func (s *Server) handleTripArchive(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	archive := r.PostFormValue("archived") != "0"
	if err := s.deps.Trips.Archive(r.Context(), t.ID, archive); err != nil {
		s.serverError(w, r, err)
		return
	}
	if archive {
		s.setFlash(w, "flash.trip_archived")
	} else {
		s.setFlash(w, "flash.trip_unarchived")
	}
	http.Redirect(w, r, "/trips", http.StatusSeeOther)
}

func (s *Server) handleTripDelete(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	if err := s.deps.Trips.Delete(r.Context(), t.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.trip_deleted")
	http.Redirect(w, r, "/trips", http.StatusSeeOther)
}

func (s *Server) handleTripAddItems(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	var ids []int64
	for _, v := range r.PostForm["item_ids"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	if err := s.deps.Trips.AddItems(r.Context(), t.ID, ids); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.trip_items_added")
	http.Redirect(w, r, tripPath(t.ID), http.StatusSeeOther)
}

func (s *Server) tripItemID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "iid"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handleTripRemoveItem(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	iid, ok := s.tripItemID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Trips.RemoveItem(r.Context(), t.ID, iid)
	switch {
	case errors.Is(err, packing.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.trip_item_removed")
	http.Redirect(w, r, tripPath(t.ID), http.StatusSeeOther)
}

func (s *Server) handleTripPack(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTrip(w, r)
	if !ok {
		return
	}
	iid, ok := s.tripItemID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	var err error
	switch r.PostFormValue("state") {
	case "packed":
		err = s.deps.Trips.SetPacked(r.Context(), t.ID, iid, true)
	case "unpacked":
		err = s.deps.Trips.SetUnpacked(r.Context(), t.ID, iid, true)
	case "repack":
		err = s.deps.Trips.SetUnpacked(r.Context(), t.ID, iid, false)
	default:
		err = s.deps.Trips.SetPacked(r.Context(), t.ID, iid, false)
	}
	switch {
	case errors.Is(err, packing.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, tripPath(t.ID), http.StatusSeeOther)
}
