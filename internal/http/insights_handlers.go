package http

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/activity"
	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/items"
)

type insightsData struct {
	In       *items.Insights
	Months   int
	Options  []int
	Lookups  lookups
	Currency string
	MaxSpend int64
	MaxWears int
	MaxColor int
	MaxBrand int
}

var monthOptions = []int{6, 12, 24, 36}

func (s *Server) handleInsights(w http.ResponseWriter, r *http.Request) {
	months, _ := strconv.Atoi(r.URL.Query().Get("months"))
	if !containsInt(monthOptions, months) {
		months = 12
	}
	in, err := s.deps.Items.Insights(r.Context(), s.today(), months)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "insights", insightsData{In: in, Months: months, Options: monthOptions, Lookups: l, Currency: s.currency(),
		MaxSpend: items.MaxCents(in.SpendByMonth), MaxWears: items.MaxCount(in.WearsByMonth), MaxColor: items.MaxCount(in.ByColor), MaxBrand: items.MaxCount(in.ByBrand)})
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

type insuranceData struct {
	Rows      []items.InsuranceRow
	Total     int64
	Currency  string
	Household *auth.Household
	Generated time.Time
	Print     bool
}

// handleInsurance renders a print-ready inventory; the browser's print
// dialog produces the PDF, so no PDF library is needed.
func (s *Server) handleInsurance(w http.ResponseWriter, r *http.Request) {
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows, total, err := s.deps.Items.InsuranceInventory(r.Context(), l.CategoryFull, func(id int64) string { return l.userName[id] }, func(id int64) string { return l.locName[id] })
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var h *auth.Household
	if hh := s.loadHousehold(); hh != nil {
		h = &hh.Household
	}
	s.render(w, r, http.StatusOK, "insurance", insuranceData{Rows: rows, Total: total, Currency: s.currency(), Household: h, Generated: s.deps.Clock.Now().In(s.location()), Print: r.URL.Query().Get("print") == "1"})
}

type activityData struct {
	Entries []activity.Entry
	Lookups lookups
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Activity.Recent(r.Context(), 200)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "activity", activityData{Entries: list, Lookups: l})
}

func (s *Server) record(r *http.Request, action, entity string, id int64, label string) {
	uid := int64(0)
	if u := currentUser(r.Context()); u != nil {
		uid = u.ID
	}
	if err := s.deps.Activity.Record(r.Context(), uid, action, entity, id, label); err != nil {
		s.deps.Log.WarnContext(r.Context(), "activity record", "err", err)
	}
}

//i18n:keys flash.bulk_updated flash.filter_saved flash.filter_removed form.error.filter_name
func (s *Server) handleBulkEdit(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	for _, v := range r.PostForm["ids"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	set := map[string]any{}
	if v := r.PostFormValue("status"); v != "" {
		set["status"] = v
	}
	if v := r.PostFormValue("condition"); v != "" {
		set["condition"] = v
	}
	if v := r.PostFormValue("location_id"); v != "" {
		if v == "none" {
			set["location_id"] = nil
		} else if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			set["location_id"] = id
		}
	}
	if v := r.PostFormValue("owner"); v != "" {
		if v == "shared" {
			set["owner_id"] = nil
		} else if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			set["owner_id"] = id
		}
	}
	if v := r.PostFormValue("category_id"); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			set["category_id"] = id
		}
	}
	if sv := r.PostForm["seasons"]; len(sv) > 0 {
		set["seasons"] = strings.Join(sv, ",")
	}
	n, err := s.deps.Items.BulkEdit(r.Context(), ids, set)
	if errors.Is(err, items.ErrInvalidInput) {
		s.handleNotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if tags := items.NormalizeTags(r.PostFormValue("tags")); len(tags) > 0 {
		if err := s.deps.Items.AddTags(r.Context(), ids, tags); err != nil {
			s.serverError(w, r, err)
			return
		}
		n = int64(len(ids))
	}
	if n > 0 {
		s.record(r, "update", "item", 0, strconv.FormatInt(n, 10))
	}
	s.setFlash(w, "flash.bulk_updated")
	http.Redirect(w, r, backTo(r, "/items?view=table"), http.StatusSeeOther)
}

func (s *Server) handleSaveFilter(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PostFormValue("name"))
	query := r.PostFormValue("query")
	u, err := url.Parse("/items?" + strings.TrimPrefix(query, "?"))
	if err != nil {
		s.handleNotFound(w, r)
		return
	}
	q := u.Query()
	q.Del("page")
	q.Del("save")
	err = s.deps.Items.SaveFilter(r.Context(), currentUser(r.Context()).ID, name, q.Encode())
	switch {
	case errors.Is(err, items.ErrInvalidInput):
		s.setFlash(w, "form.error.filter_name")
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		s.setFlash(w, "flash.filter_saved")
	}
	http.Redirect(w, r, "/items?"+q.Encode(), http.StatusSeeOther)
}

func (s *Server) handleDeleteFilter(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Items.DeleteFilter(r.Context(), currentUser(r.Context()).ID, id)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.filter_removed")
	http.Redirect(w, r, "/items", http.StatusSeeOther)
}

type settingsData struct {
	Form        form
	SizeSystems []string
	Timezones   []string
	Locales     []string
}

//i18n:keys flash.settings_saved form.error.coords
func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	s.render(w, r, status, "settings", settingsData{Form: f, SizeSystems: sizeSystems, Timezones: commonTimezones, Locales: s.supportedLocales()})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	h := s.loadHousehold()
	f := form{Values: map[string]string{}, Errors: map[string]string{}}
	if h != nil {
		f.Values["household_name"], f.Values["currency"], f.Values["size_system"], f.Values["timezone"], f.Values["locale"] = h.Name, h.Currency, h.DefaultSizeSystem, h.Timezone, h.DefaultLocale
		if h.Latitude != nil && h.Longitude != nil {
			f.Values["latitude"], f.Values["longitude"] = strconv.FormatFloat(*h.Latitude, 'f', 4, 64), strconv.FormatFloat(*h.Longitude, 'f', 4, 64)
		}
	}
	s.settingsPage(w, r, http.StatusOK, f)
}

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "household_name", "currency", "size_system", "timezone", "locale", "latitude", "longitude")
	requireFields(&f, "household_name")
	var lat, lon *float64
	if f.Value("latitude") != "" || f.Value("longitude") != "" {
		la, err1 := strconv.ParseFloat(strings.ReplaceAll(f.Value("latitude"), ",", "."), 64)
		lo, err2 := strconv.ParseFloat(strings.ReplaceAll(f.Value("longitude"), ",", "."), 64)
		if err1 != nil || err2 != nil || la < -90 || la > 90 || lo < -180 || lo > 180 {
			f.fail("latitude", "form.error.coords")
		} else {
			lat, lon = &la, &lo
		}
	}
	if !currencyRE.MatchString(f.Value("currency")) {
		f.fail("currency", "form.error.currency")
	}
	if !contains(sizeSystems, f.Value("size_system")) {
		f.fail("size_system", "form.error.size_system")
	}
	if _, err := time.LoadLocation(f.Value("timezone")); err != nil || f.Value("timezone") == "" {
		f.fail("timezone", "form.error.timezone")
	}
	if !s.validLocale(f.Value("locale")) {
		f.fail("locale", "form.error.locale")
	}
	if !f.HasErrors() {
		err := s.deps.Auth.UpdateHousehold(r.Context(), auth.Household{Name: f.Value("household_name"), Currency: f.Value("currency"), DefaultSizeSystem: f.Value("size_system"), DefaultLocale: f.Value("locale"), Timezone: f.Value("timezone"), Latitude: lat, Longitude: lon})
		if err != nil && !errors.Is(err, auth.ErrInvalidInput) {
			s.serverError(w, r, err)
			return
		} else if err != nil {
			f.fail("household_name", "form.error.required")
		}
	}
	if f.HasErrors() {
		s.settingsPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.refreshHousehold()
	s.record(r, "update", "household", 1, f.Value("household_name"))
	s.setFlash(w, "flash.settings_saved")
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}
