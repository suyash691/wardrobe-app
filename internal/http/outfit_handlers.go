package http

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/outfits"
	"github.com/susaluj/wardrobe/internal/weather"
	"github.com/susaluj/wardrobe/internal/wishlist"
)

func outfitPath(id int64) string { return "/outfits/" + strconv.FormatInt(id, 10) }

type outfitsData struct {
	Outfits   []outfits.Outfit
	Suggested []outfits.Outfit
	Occasion  string
	Occasions []string
	Items     map[int64]items.Item
	Lookups   lookups
	Weather   *weather.Forecast
}

// todayWeather returns nil when weather is off or the forecast fails; the
// page just omits the hint.
func (s *Server) todayWeather(r *http.Request) *weather.Forecast {
	h := s.loadHousehold()
	if s.deps.Weather == nil || h == nil || h.Latitude == nil || h.Longitude == nil {
		return nil
	}
	f, err := s.deps.Weather.Today(r.Context(), *h.Latitude, *h.Longitude, h.Timezone)
	if err != nil {
		s.deps.Log.WarnContext(r.Context(), "weather", "err", err)
		return nil
	}
	return f
}

// fitsWeather keeps outfits whose pieces are tagged for the forecast season
// (or all year, or untagged).
func fitsWeather(o outfits.Outfit, byID map[int64]items.Item, season string) bool {
	for _, id := range o.ItemIDs {
		it, ok := byID[id]
		if !ok || len(it.Seasons) == 0 {
			continue
		}
		if !contains(it.Seasons, season) && !contains(it.Seasons, "all") {
			return false
		}
	}
	return true
}

// itemsByID loads the items an outfit list refers to, in one query.
func (s *Server) itemsByID(r *http.Request, list []outfits.Outfit) (map[int64]items.Item, error) {
	out := map[int64]items.Item{}
	seen := map[int64]bool{}
	for _, o := range list {
		for _, id := range o.ItemIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			it, err := s.deps.Items.Get(r.Context(), id)
			if errors.Is(err, items.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			out[id] = *it
		}
	}
	return out, nil
}

func (s *Server) handleOutfits(w http.ResponseWriter, r *http.Request) {
	occ := r.URL.Query().Get("occasion")
	if !contains(outfits.Occasions, occ) {
		occ = ""
	}
	list, err := s.deps.Outfits.List(r.Context(), outfits.Filter{Occasion: occ})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sug, err := s.deps.Outfits.Suggest(r.Context(), occ, 6)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	byID, err := s.itemsByID(r, append(append([]outfits.Outfit{}, list...), sug...))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	wx := s.todayWeather(r)
	if wx != nil {
		var kept []outfits.Outfit
		for _, o := range sug {
			if fitsWeather(o, byID, wx.Season) {
				kept = append(kept, o)
			}
		}
		if len(kept) > 0 {
			sug = kept
		}
	}
	if len(sug) > 3 {
		sug = sug[:3]
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "outfits", outfitsData{Outfits: list, Suggested: sug, Occasion: occ, Occasions: outfits.Occasions, Items: byID, Lookups: l, Weather: wx})
}

type outfitFormData struct {
	Form      form
	Outfit    *outfits.Outfit
	Items     []items.Item
	Occasions []string
	Lookups   lookups
	MaxBytes  int64
}

func (d outfitFormData) Has(id int64) bool {
	return contains(splitCSV(d.Form.Value("item_ids")), strconv.FormatInt(id, 10))
}

func (d outfitFormData) Checked(field, v string) bool {
	return contains(splitCSV(d.Form.Value(field)), v)
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range splitComma(s) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitComma(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return out
}

func (s *Server) outfitFormPage(w http.ResponseWriter, r *http.Request, status int, f form, o *outfits.Outfit) {
	list, _, err := s.deps.Items.List(r.Context(), items.Filter{Sort: "name", Limit: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "outfit_form", outfitFormData{Form: f, Outfit: o, Items: list, Occasions: outfits.Occasions, Lookups: l, MaxBytes: s.deps.Images.MaxBytes})
}

func (s *Server) handleOutfitNew(w http.ResponseWriter, r *http.Request) {
	f := form{Values: map[string]string{"owner": strconv.FormatInt(currentUser(r.Context()).ID, 10)}, Errors: map[string]string{}}
	if id := r.URL.Query().Get("item"); id != "" {
		f.Values["item_ids"] = id
	}
	s.outfitFormPage(w, r, http.StatusOK, f, nil)
}

//i18n:keys form.error.items form.error.name flash.outfit_created flash.outfit_deleted flash.outfit_worn flash.outfit_photo_saved
func (s *Server) parseOutfitForm(r *http.Request, o *outfits.Outfit) form {
	f := newForm(r, "name", "owner", "notes")
	f.Values["item_ids"] = joinComma(r.PostForm["item_ids"])
	f.Values["occasions"] = joinComma(r.PostForm["occasions"])
	requireFields(&f, "name")
	o.Name, o.Notes = f.Value("name"), f.Value("notes")
	o.OwnerID = nil
	if v := f.Value("owner"); v != "" && v != "shared" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			o.OwnerID = &id
		}
	}
	o.Occasions = r.PostForm["occasions"]
	o.ItemIDs = nil
	for _, v := range r.PostForm["item_ids"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			o.ItemIDs = append(o.ItemIDs, id)
		}
	}
	if len(o.ItemIDs) == 0 {
		f.fail("item_ids", "form.error.items")
	}
	return f
}

func joinComma(v []string) string {
	out := ""
	for i, p := range v {
		if i > 0 {
			out += ","
		}
		out += p
	}
	return out
}

func (s *Server) handleOutfitCreate(w http.ResponseWriter, r *http.Request) {
	o := &outfits.Outfit{CreatedBy: currentUser(r.Context()).ID}
	f := s.parseOutfitForm(r, o)
	if !f.HasErrors() {
		if err := s.deps.Outfits.Create(r.Context(), o); err != nil {
			if errors.Is(err, outfits.ErrInvalidInput) {
				f.fail("item_ids", "form.error.items")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.outfitFormPage(w, r, http.StatusUnprocessableEntity, f, nil)
		return
	}
	s.saveOutfitPhoto(r, o.ID)
	s.record(r, "create", "outfit", o.ID, o.Name)
	s.setFlash(w, "flash.outfit_created")
	http.Redirect(w, r, outfitPath(o.ID), http.StatusSeeOther)
}

func (s *Server) saveOutfitPhoto(r *http.Request, id int64) string {
	if r.MultipartForm == nil {
		return ""
	}
	for _, fh := range r.MultipartForm.File["photo"] {
		if fh.Size == 0 {
			continue
		}
		file, err := fh.Open()
		if err != nil {
			return "flash.error.photo_invalid"
		}
		raw, _, _ := auth.NewToken()
		res, err := s.deps.Images.Save(file, "outfits/"+strconv.FormatInt(id, 10), raw[:16])
		_ = file.Close()
		switch {
		case errors.Is(err, images.ErrTooLarge):
			return "flash.error.photo_too_large"
		case err != nil:
			return "flash.error.photo_invalid"
		}
		old, oldThumb, err := s.deps.Outfits.SetPhoto(r.Context(), id, res.Path, res.ThumbPath)
		if err != nil {
			s.deps.Images.Remove(res.Path, res.ThumbPath)
			return "flash.error.photo_invalid"
		}
		s.deps.Images.Remove(old, oldThumb)
		return "flash.outfit_photo_saved"
	}
	return ""
}

func (s *Server) loadOutfit(w http.ResponseWriter, r *http.Request) (*outfits.Outfit, bool) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return nil, false
	}
	o, err := s.deps.Outfits.Get(r.Context(), id)
	if errors.Is(err, outfits.ErrNotFound) {
		s.handleNotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return o, true
}

type outfitData struct {
	Outfit   *outfits.Outfit
	Items    []items.Item
	Lookups  lookups
	Today    string
	MaxBytes int64
}

func (s *Server) handleOutfit(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	byID, err := s.itemsByID(r, []outfits.Outfit{*o})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var list []items.Item
	for _, id := range o.ItemIDs {
		if it, ok := byID[id]; ok {
			list = append(list, it)
		}
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "outfit", outfitData{Outfit: o, Items: list, Lookups: l, Today: s.today().Format("2006-01-02"), MaxBytes: s.deps.Images.MaxBytes})
}

func (s *Server) handleOutfitEdit(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	f := form{Values: map[string]string{"name": o.Name, "notes": o.Notes, "owner": "shared", "occasions": joinComma(o.Occasions)}, Errors: map[string]string{}}
	if o.OwnerID != nil {
		f.Values["owner"] = strconv.FormatInt(*o.OwnerID, 10)
	}
	ids := make([]string, len(o.ItemIDs))
	for i, id := range o.ItemIDs {
		ids[i] = strconv.FormatInt(id, 10)
	}
	f.Values["item_ids"] = joinComma(ids)
	s.outfitFormPage(w, r, http.StatusOK, f, o)
}

func (s *Server) handleOutfitUpdate(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	f := s.parseOutfitForm(r, o)
	if !f.HasErrors() {
		if err := s.deps.Outfits.Update(r.Context(), o); err != nil {
			if errors.Is(err, outfits.ErrInvalidInput) {
				f.fail("item_ids", "form.error.items")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.outfitFormPage(w, r, http.StatusUnprocessableEntity, f, o)
		return
	}
	s.saveOutfitPhoto(r, o.ID)
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, outfitPath(o.ID), http.StatusSeeOther)
}

func (s *Server) handleOutfitDelete(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	if err := s.deps.Outfits.Delete(r.Context(), o.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.record(r, "delete", "outfit", o.ID, o.Name)
	s.setFlash(w, "flash.outfit_deleted")
	http.Redirect(w, r, "/outfits", http.StatusSeeOther)
}

func (s *Server) handleOutfitWear(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	today := s.today()
	worn, ok := parseDate(r.PostFormValue("date"))
	if !ok || (worn != nil && worn.After(today)) {
		key := "flash.error.date"
		if ok {
			key = "flash.error.future_date"
		}
		s.setFlash(w, key)
		http.Redirect(w, r, backTo(r, outfitPath(o.ID)), http.StatusSeeOther)
		return
	}
	if worn == nil {
		worn = &today
	}
	if _, err := s.deps.Outfits.Wear(r.Context(), o.ID, currentUser(r.Context()).ID, *worn); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.outfit_worn")
	http.Redirect(w, r, backTo(r, outfitPath(o.ID)), http.StatusSeeOther)
}

func (s *Server) handleOutfitPhoto(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	if key := s.saveOutfitPhoto(r, o.ID); key != "" {
		s.setFlash(w, key)
	}
	http.Redirect(w, r, outfitPath(o.ID), http.StatusSeeOther)
}

func (s *Server) handleOutfitPhotoGet(w http.ResponseWriter, r *http.Request) {
	o, ok := s.loadOutfit(w, r)
	if !ok {
		return
	}
	path := o.PhotoPath
	if r.URL.Query().Get("size") == "thumb" {
		path = o.ThumbPath
	}
	if path == "" {
		http.NotFound(w, r)
		return
	}
	f, err := s.deps.Images.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", o.UpdatedAt, f)
}

type wishlistData struct {
	Open     []wishlist.Wish
	Bought   []wishlist.Wish
	Total    int64
	Form     form
	EditID   int64
	Items    []items.Item
	Lookups  lookups
	Currency string
}

//i18n:keys flash.wish_added flash.wish_bought flash.wish_removed form.error.url priority.1 priority.2 priority.3
func (s *Server) wishlistPage(w http.ResponseWriter, r *http.Request, status int, f form, editID int64) {
	ctx := r.Context()
	open, err := s.deps.Wishlist.List(ctx, false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	bought, err := s.deps.Wishlist.List(ctx, true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	total, err := s.deps.Wishlist.Total(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	list, _, err := s.deps.Items.List(ctx, items.Filter{Sort: "name", Limit: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "wishlist", wishlistData{Open: open, Bought: bought, Total: total, Form: f, EditID: editID, Items: list, Lookups: l, Currency: s.currency()})
}

func (s *Server) handleWishlist(w http.ResponseWriter, r *http.Request) {
	f := form{Values: map[string]string{"priority": "2"}, Errors: map[string]string{}}
	var editID int64
	if id, err := strconv.ParseInt(r.URL.Query().Get("edit"), 10, 64); err == nil {
		if wsh, err := s.deps.Wishlist.Get(r.Context(), id); err == nil && wsh.BoughtAt == nil {
			editID = id
			f.Values["name"], f.Values["url"], f.Values["notes"] = wsh.Name, wsh.URL, wsh.Notes
			f.Values["priority"] = strconv.Itoa(wsh.Priority)
			if wsh.PriceCents != nil {
				f.Values["price"] = formatMoneyInput(*wsh.PriceCents)
			}
			if wsh.ReplacesItemID != nil {
				f.Values["replaces"] = strconv.FormatInt(*wsh.ReplacesItemID, 10)
			}
		}
	}
	s.wishlistPage(w, r, http.StatusOK, f, editID)
}

func formatMoneyInput(cents int64) string {
	return strconv.FormatInt(cents/100, 10) + "." + strconv.FormatInt(cents%100+100, 10)[1:]
}

func (s *Server) parseWishForm(r *http.Request, wsh *wishlist.Wish) form {
	f := newForm(r, "name", "url", "price", "priority", "notes", "replaces")
	requireFields(&f, "name")
	wsh.Name, wsh.URL, wsh.Notes = f.Value("name"), f.Value("url"), f.Value("notes")
	wsh.Priority, _ = strconv.Atoi(f.Value("priority"))
	if wsh.Priority < 1 || wsh.Priority > 3 {
		wsh.Priority = 2
	}
	wsh.PriceCents = nil
	if p := f.Value("price"); p != "" {
		cents, ok := parseMoney(p)
		if !ok {
			f.fail("price", "form.error.price")
		}
		wsh.PriceCents = &cents
	}
	wsh.ReplacesItemID = nil
	if id, err := strconv.ParseInt(f.Value("replaces"), 10, 64); err == nil && id > 0 {
		wsh.ReplacesItemID = &id
	}
	return f
}

func (s *Server) handleWishCreate(w http.ResponseWriter, r *http.Request) {
	wsh := &wishlist.Wish{UserID: currentUser(r.Context()).ID}
	f := s.parseWishForm(r, wsh)
	if !f.HasErrors() {
		if err := s.deps.Wishlist.Create(r.Context(), wsh); err != nil {
			if errors.Is(err, wishlist.ErrInvalidInput) {
				f.fail("url", "form.error.url")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.wishlistPage(w, r, http.StatusUnprocessableEntity, f, 0)
		return
	}
	s.record(r, "create", "wish", wsh.ID, wsh.Name)
	s.setFlash(w, "flash.wish_added")
	http.Redirect(w, r, "/wishlist", http.StatusSeeOther)
}

func (s *Server) loadWish(w http.ResponseWriter, r *http.Request) (*wishlist.Wish, bool) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return nil, false
	}
	wsh, err := s.deps.Wishlist.Get(r.Context(), id)
	if errors.Is(err, wishlist.ErrNotFound) {
		s.handleNotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return wsh, true
}

func (s *Server) handleWishUpdate(w http.ResponseWriter, r *http.Request) {
	wsh, ok := s.loadWish(w, r)
	if !ok {
		return
	}
	f := s.parseWishForm(r, wsh)
	if !f.HasErrors() {
		err := s.deps.Wishlist.Update(r.Context(), wsh)
		switch {
		case errors.Is(err, wishlist.ErrInvalidInput):
			f.fail("url", "form.error.url")
		case errors.Is(err, wishlist.ErrNotFound):
			s.handleNotFound(w, r)
			return
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.wishlistPage(w, r, http.StatusUnprocessableEntity, f, wsh.ID)
		return
	}
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, "/wishlist", http.StatusSeeOther)
}

func (s *Server) handleWishBought(w http.ResponseWriter, r *http.Request) {
	wsh, ok := s.loadWish(w, r)
	if !ok {
		return
	}
	var itemID *int64
	if id, err := strconv.ParseInt(r.PostFormValue("item_id"), 10, 64); err == nil && id > 0 {
		itemID = &id
	}
	err := s.deps.Wishlist.MarkBought(r.Context(), wsh.ID, itemID)
	switch {
	case errors.Is(err, wishlist.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.wish_bought")
	if itemID == nil && r.PostFormValue("add_item") == "1" {
		http.Redirect(w, r, "/items/new?name="+urlQuery(wsh.Name)+"&price="+urlQuery(moneyOrEmpty(wsh.PriceCents)), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/wishlist", http.StatusSeeOther)
}

func moneyOrEmpty(c *int64) string {
	if c == nil {
		return ""
	}
	return formatMoneyInput(*c)
}

func (s *Server) handleWishDelete(w http.ResponseWriter, r *http.Request) {
	wsh, ok := s.loadWish(w, r)
	if !ok {
		return
	}
	if err := s.deps.Wishlist.Delete(r.Context(), wsh.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.wish_removed")
	http.Redirect(w, r, "/wishlist", http.StatusSeeOther)
}

func urlQuery(s string) string { return url.QueryEscape(s) }
