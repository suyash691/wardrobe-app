package http

import (
	"errors"
	"fmt"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/i18n"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/outfits"
)

const pageSize = 48

// lookups carries the id -> label maps every item page needs.
type lookups struct {
	Users      []auth.User
	Categories []items.Category
	Locations  []items.Location
	Tags       []string
	ItemNames  map[int64]string
	userName   map[int64]string
	catLabel   map[int64]string
	locName    map[int64]string
	catParent  map[int64]string
}

func (l lookups) Owner(id *int64, shared string) string {
	if id == nil {
		return shared
	}
	return l.userName[*id]
}

func (l lookups) Category(id int64) string { return l.catLabel[id] }

// OwnerKey resolves the string owner id used by insight buckets.
func (l lookups) OwnerKey(key, shared string) string {
	if key == "" {
		return shared
	}
	id, err := strconv.ParseInt(key, 10, 64)
	if err != nil {
		return key
	}
	return l.userName[id]
}

func (l lookups) CategoryFull(id int64) string {
	if p, ok := l.catParent[id]; ok {
		return p + " › " + l.catLabel[id]
	}
	return l.catLabel[id]
}

func (l lookups) Location(id *int64) string {
	if id == nil {
		return ""
	}
	return l.locName[*id]
}

type categoryOption struct {
	ID    int64
	Label string
	Child bool
}

func (l lookups) CategoryOptions() []categoryOption {
	var out []categoryOption
	for _, c := range l.Categories {
		if c.ParentID != nil {
			continue
		}
		out = append(out, categoryOption{ID: c.ID, Label: l.catLabel[c.ID]})
		for _, ch := range l.Categories {
			if ch.ParentID != nil && *ch.ParentID == c.ID {
				out = append(out, categoryOption{ID: ch.ID, Label: l.catLabel[ch.ID], Child: true})
			}
		}
	}
	return out
}

func (s *Server) lookups(r *http.Request) (lookups, error) {
	ctx := r.Context()
	loc := i18n.FromContext(ctx)
	var l lookups
	var err error
	if l.Users, err = s.deps.Auth.Users(ctx); err != nil {
		return l, err
	}
	if l.Categories, err = s.deps.Items.Categories(ctx); err != nil {
		return l, err
	}
	if l.Locations, err = s.deps.Items.Locations(ctx); err != nil {
		return l, err
	}
	if l.Tags, err = s.deps.Items.Tags(ctx); err != nil {
		return l, err
	}
	l.userName, l.catLabel, l.locName, l.catParent, l.ItemNames = map[int64]string{}, map[int64]string{}, map[int64]string{}, map[int64]string{}, map[int64]string{}
	all, _, err := s.deps.Items.List(ctx, items.Filter{Limit: 500})
	if err != nil {
		return l, err
	}
	for _, it := range all {
		l.ItemNames[it.ID] = it.Name
	}
	for _, u := range l.Users {
		l.userName[u.ID] = u.Name
	}
	for _, c := range l.Categories {
		if c.Key != "" {
			l.catLabel[c.ID] = loc.T(c.Key)
		} else {
			l.catLabel[c.ID] = c.Name
		}
	}
	for _, c := range l.Categories {
		if c.ParentID != nil {
			l.catParent[c.ID] = l.catLabel[*c.ParentID]
		}
	}
	for _, x := range l.Locations {
		l.locName[x.ID] = x.Name
	}
	return l, nil
}

type itemsData struct {
	Items         []items.Item
	Total         int
	Page          int
	Pages         int
	View          string
	Filter        items.Filter
	Query         url.Values
	Lookups       lookups
	Statuses      []string
	Colors        []string
	Seasons       []string
	Sorts         []string
	Currency      string
	Unworn        int
	UnwornOptions []int
	Saved         []items.SavedFilter
	RawQuery      string
}

var unwornOptions = []int{1, 3, 6, 12}

func (d itemsData) PageURL(page int) string {
	q := url.Values{}
	for k, v := range d.Query {
		q[k] = v
	}
	q.Set("page", strconv.Itoa(page))
	return "/items?" + q.Encode()
}

func (d itemsData) ViewURL(view string) string {
	q := url.Values{}
	for k, v := range d.Query {
		q[k] = v
	}
	q.Set("view", view)
	q.Del("page")
	return "/items?" + q.Encode()
}

func (s *Server) currency() string {
	if h := s.loadHousehold(); h != nil {
		return h.Currency
	}
	return "EUR"
}

func parseFilter(q url.Values, today time.Time) (items.Filter, int, int) {
	f := items.Filter{Query: strings.TrimSpace(q.Get("q")), Sort: q.Get("sort")}
	unworn, _ := strconv.Atoi(q.Get("unworn"))
	if unworn > 0 && unworn <= 120 {
		since := today.AddDate(0, -unworn, 0)
		f.UnwornSince = &since
	} else {
		unworn = 0
	}
	switch owner := q.Get("owner"); owner {
	case "", "all":
	case "shared":
		f.Shared = true
	default:
		if id, err := strconv.ParseInt(owner, 10, 64); err == nil {
			f.OwnerID = &id
		}
	}
	if id, err := strconv.ParseInt(q.Get("category"), 10, 64); err == nil && id > 0 {
		f.CategoryID = &id
	}
	if id, err := strconv.ParseInt(q.Get("location"), 10, 64); err == nil && id > 0 {
		f.LocationID = &id
	}
	if c := q.Get("color"); contains(items.Colors, c) {
		f.Color = c
	}
	if c := q.Get("season"); contains(items.Seasons, c) {
		f.Season = c
	}
	if c := q.Get("status"); contains(items.Statuses, c) {
		f.Status = c
	}
	f.Tag = strings.TrimSpace(q.Get("tag"))
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	f.Limit, f.Offset = pageSize, (page-1)*pageSize
	return f, page, unworn
}

func (s *Server) handleItems(w http.ResponseWriter, r *http.Request) {
	f, page, unworn := parseFilter(r.URL.Query(), s.today())
	list, total, err := s.deps.Items.List(r.Context(), f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	view := "grid"
	if r.URL.Query().Get("view") == "table" {
		view = "table"
	}
	saved, err := s.deps.Items.SavedFilters(r.Context(), currentUser(r.Context()).ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "items", itemsData{
		Items: list, Total: total, Page: page, Pages: int(math.Ceil(float64(total) / pageSize)), View: view, Filter: f, Query: r.URL.Query(),
		Lookups: l, Statuses: items.Statuses, Colors: items.Colors, Seasons: items.Seasons, Sorts: items.SortKeys, Currency: s.currency(),
		Unworn: unworn, UnwornOptions: unwornOptions, Saved: saved, RawQuery: r.URL.RawQuery,
	})
}

type itemFormData struct {
	Form       form
	Item       *items.Item
	Lookups    lookups
	Statuses   []string
	Conditions []string
	Colors     []string
	Seasons    []string
	Currency   string
	MaxBytes   int64
}

func (d itemFormData) Checked(field, value string) bool {
	return contains(strings.Split(d.Form.Value(field), ","), value)
}

func (s *Server) itemFormPage(w http.ResponseWriter, r *http.Request, status int, f form, it *items.Item) {
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "item_form", itemFormData{Form: f, Item: it, Lookups: l, Statuses: items.Statuses, Conditions: items.Conditions,
		Colors: items.Colors, Seasons: items.Seasons, Currency: s.currency(), MaxBytes: s.deps.Images.MaxBytes})
}

func itemToForm(it *items.Item) form {
	f := form{Values: map[string]string{}, Errors: map[string]string{}}
	f.Values["name"], f.Values["brand"], f.Values["size"], f.Values["material"], f.Values["store"], f.Values["notes"] = it.Name, it.Brand, it.Size, it.Material, it.Store, it.Notes
	f.Values["category_id"] = strconv.FormatInt(it.CategoryID, 10)
	f.Values["owner"] = "shared"
	if it.OwnerID != nil {
		f.Values["owner"] = strconv.FormatInt(*it.OwnerID, 10)
	}
	f.Values["colors"], f.Values["seasons"] = strings.Join(it.Colors, ","), strings.Join(it.Seasons, ",")
	f.Values["condition"], f.Values["status"] = it.Condition, it.Status
	f.Values["quantity"] = strconv.Itoa(it.Quantity)
	if it.PriceCents != nil {
		f.Values["price"] = fmt.Sprintf("%d.%02d", *it.PriceCents/100, *it.PriceCents%100)
	}
	if it.PurchasedAt != nil {
		f.Values["purchased_at"] = it.PurchasedAt.Format("2006-01-02")
	}
	if it.LocationID != nil {
		f.Values["location_id"] = strconv.FormatInt(*it.LocationID, 10)
	}
	f.Values["tags"] = strings.Join(it.Tags, ", ")
	return f
}

//i18n:keys form.error.category form.error.price form.error.date form.error.quantity form.error.photo_too_large form.error.photo_invalid
func (s *Server) parseItemForm(r *http.Request, it *items.Item) form {
	f := newForm(r, "name", "brand", "size", "material", "store", "notes", "category_id", "owner", "condition", "status", "quantity", "price", "purchased_at", "location_id", "tags")
	f.Values["colors"] = strings.Join(r.PostForm["colors"], ",")
	f.Values["seasons"] = strings.Join(r.PostForm["seasons"], ",")
	requireFields(&f, "name")

	it.Name, it.Brand, it.Size, it.Material, it.Store, it.Notes = f.Value("name"), f.Value("brand"), f.Value("size"), f.Value("material"), f.Value("store"), f.Value("notes")
	if id, err := strconv.ParseInt(f.Value("category_id"), 10, 64); err == nil && id > 0 {
		it.CategoryID = id
	} else {
		f.fail("category_id", "form.error.category")
	}
	it.OwnerID = nil
	if o := f.Value("owner"); o != "" && o != "shared" {
		if id, err := strconv.ParseInt(o, 10, 64); err == nil {
			it.OwnerID = &id
		}
	}
	it.Colors, it.Seasons = r.PostForm["colors"], r.PostForm["seasons"]
	it.Condition, it.Status = f.Value("condition"), f.Value("status")
	if it.Condition == "" {
		it.Condition = "good"
	}
	if it.Status == "" {
		it.Status = "active"
	}
	if q, err := strconv.Atoi(f.Value("quantity")); err == nil && q >= 1 && q <= 999 {
		it.Quantity = q
	} else if f.Value("quantity") == "" {
		it.Quantity = 1
	} else {
		f.fail("quantity", "form.error.quantity")
	}
	it.PriceCents = nil
	if p := f.Value("price"); p != "" {
		cents, ok := parseMoney(p)
		if !ok {
			f.fail("price", "form.error.price")
		} else {
			it.PriceCents = &cents
		}
	}
	it.PurchasedAt = nil
	if d := f.Value("purchased_at"); d != "" {
		t, err := time.Parse("2006-01-02", d)
		if err != nil {
			f.fail("purchased_at", "form.error.date")
		} else {
			it.PurchasedAt = &t
		}
	}
	it.LocationID = nil
	if id, err := strconv.ParseInt(f.Value("location_id"), 10, 64); err == nil && id > 0 {
		it.LocationID = &id
	}
	it.Tags = items.NormalizeTags(f.Value("tags"))
	return f
}

func parseMoney(s string) (int64, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 || v > 1e9 {
		return 0, false
	}
	return int64(math.Round(v * 100)), true
}

func (s *Server) handleItemNew(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := form{Values: map[string]string{"owner": strconv.FormatInt(currentUser(r.Context()).ID, 10), "quantity": "1", "condition": "good", "status": "active",
		"name": strings.TrimSpace(q.Get("name")), "price": strings.TrimSpace(q.Get("price"))}, Errors: map[string]string{}}
	s.itemFormPage(w, r, http.StatusOK, f, nil)
}

func (s *Server) handleItemCreate(w http.ResponseWriter, r *http.Request) {
	it := &items.Item{CreatedBy: currentUser(r.Context()).ID}
	f := s.parseItemForm(r, it)
	if !f.HasErrors() {
		if err := s.deps.Items.Create(r.Context(), it); err != nil {
			if errors.Is(err, items.ErrInvalidInput) {
				f.fail("name", "form.error.required")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.itemFormPage(w, r, http.StatusUnprocessableEntity, f, nil)
		return
	}
	s.record(r, "create", "item", it.ID, it.Name)
	if key := s.savePhotos(r, it.ID); key != "" {
		s.setFlash(w, key)
	} else {
		s.setFlash(w, "flash.item_created")
	}
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func (s *Server) loadItem(w http.ResponseWriter, r *http.Request) (*items.Item, bool) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return nil, false
	}
	it, err := s.deps.Items.Get(r.Context(), id)
	if errors.Is(err, items.ErrNotFound) {
		s.handleNotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return it, true
}

type itemData struct {
	Item       *items.Item
	Photos     []items.Photo
	Wears      []items.Wear
	Today      string
	TodayDate  time.Time
	Lookups    lookups
	Currency   string
	MaxBytes   int64
	Care       *items.Care
	CareFields []string
	CareOpts   map[string][]string
	Repairs    []items.Repair
	Loans      []items.Loan
	OpenLoan   *items.Loan
	Disposal   *items.Disposal
	Kinds      []string
	Purchase   *items.Purchase
	Outfits    []outfits.Outfit
	// FormName and Form carry a failed inline form back to the page.
	FormName string
	Form     form
}

func (s *Server) handleItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	s.renderItemWithErrors(w, r, it, "", form{Values: map[string]string{}, Errors: map[string]string{}})
}

func (s *Server) renderItemWithErrors(w http.ResponseWriter, r *http.Request, it *items.Item, formName string, f form) {
	ctx := r.Context()
	d := itemData{Item: it, Today: s.today().Format("2006-01-02"), TodayDate: s.today(), Currency: s.currency(), MaxBytes: s.deps.Images.MaxBytes,
		CareFields: items.CareFields, CareOpts: items.CareOptions, Kinds: items.DisposalKinds, FormName: formName, Form: f}
	var err error
	steps := []func() error{
		func() error { d.Photos, err = s.deps.Items.Photos(ctx, it.ID); return err },
		func() error { d.Wears, err = s.deps.Items.Wears(ctx, it.ID, 30); return err },
		func() error { d.Lookups, err = s.lookups(r); return err },
		func() error { d.Care, err = s.deps.Items.Care(ctx, it.ID); return err },
		func() error { d.Repairs, err = s.deps.Items.Repairs(ctx, it.ID); return err },
		func() error { d.Loans, err = s.deps.Items.Loans(ctx, it.ID); return err },
		func() error { d.Purchase, err = s.deps.Items.Purchase(ctx, it.ID); return err },
		func() error { d.Outfits, err = s.deps.Outfits.List(ctx, outfits.Filter{ItemID: &it.ID}); return err },
		func() error {
			d.Disposal, err = s.deps.Items.Disposal(ctx, it.ID)
			if errors.Is(err, items.ErrNotFound) {
				d.Disposal, err = nil, nil
			}
			return err
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	for i := range d.Loans {
		if d.Loans[i].ReturnedOn == nil {
			d.OpenLoan = &d.Loans[i]
		}
	}
	status := http.StatusOK
	if f.HasErrors() {
		status = http.StatusUnprocessableEntity
	}
	s.render(w, r, status, "item", d)
}

func (s *Server) handleItemEdit(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	s.itemFormPage(w, r, http.StatusOK, itemToForm(it), it)
}

func (s *Server) handleItemUpdate(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	f := s.parseItemForm(r, it)
	if !f.HasErrors() {
		if err := s.deps.Items.Update(r.Context(), it); err != nil {
			if errors.Is(err, items.ErrInvalidInput) {
				f.fail("name", "form.error.required")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.itemFormPage(w, r, http.StatusUnprocessableEntity, f, it)
		return
	}
	s.record(r, "update", "item", it.ID, it.Name)
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func (s *Server) handleItemDelete(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	if err := s.deps.Items.Delete(r.Context(), it.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.record(r, "delete", "item", it.ID, it.Name)
	s.setFlash(w, "flash.item_deleted")
	http.Redirect(w, r, "/items", http.StatusSeeOther)
}

func (s *Server) handleItemDuplicate(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	dup, err := s.deps.Items.Duplicate(r.Context(), it.ID, currentUser(r.Context()).ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.item_duplicated")
	http.Redirect(w, r, "/items/"+strconv.FormatInt(dup.ID, 10)+"/edit", http.StatusSeeOther)
}

// savePhotos stores every "photos" file in the multipart form. It returns a
// flash key describing the first problem, or "" when all files were saved.
// When the item has no colours yet, the first photo's dominant colours are
// applied so a quick camera add still ends up filterable by colour.
//
//i18n:keys flash.item_created flash.item_deleted flash.item_duplicated flash.photos_added flash.photo_removed flash.cover_set flash.error.photo_too_large flash.error.photo_invalid flash.location_created flash.location_deleted flash.error.location_in_use
func (s *Server) savePhotos(r *http.Request, itemID int64) string {
	if r.MultipartForm == nil {
		return ""
	}
	var files []*multipart.FileHeader
	for _, fh := range r.MultipartForm.File["photos"] {
		if fh.Size > 0 {
			files = append(files, fh)
		}
	}
	for _, fh := range files {
		f, err := fh.Open()
		if err != nil {
			return "flash.error.photo_invalid"
		}
		raw, _, err := auth.NewToken()
		if err != nil {
			_ = f.Close()
			return "flash.error.photo_invalid"
		}
		res, err := s.deps.Images.Save(f, "items/"+strconv.FormatInt(itemID, 10), raw[:16])
		_ = f.Close()
		switch {
		case errors.Is(err, images.ErrTooLarge):
			return "flash.error.photo_too_large"
		case err != nil:
			return "flash.error.photo_invalid"
		}
		p := &items.Photo{ItemID: itemID, Path: res.Path, ThumbPath: res.ThumbPath, Width: res.Width, Height: res.Height}
		if err := s.deps.Items.AddPhoto(r.Context(), p); err != nil {
			s.deps.Images.Remove(res.Path, res.ThumbPath)
			return "flash.error.photo_invalid"
		}
		if len(res.Colors) > 0 {
			if it, err := s.deps.Items.Get(r.Context(), itemID); err == nil && len(it.Colors) == 0 {
				it.Colors = res.Colors
				_ = s.deps.Items.Update(r.Context(), it)
			}
		}
	}
	return ""
}

func (s *Server) handlePhotoUpload(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	key := s.savePhotos(r, it.ID)
	if key == "" {
		key = "flash.photos_added"
	}
	s.setFlash(w, key)
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func photoID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "pid"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handlePhotoCover(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	pid, ok := photoID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Items.SetCover(r.Context(), it.ID, pid)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.cover_set")
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func (s *Server) handlePhotoDelete(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	pid, ok := photoID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	p, err := s.deps.Items.DeletePhoto(r.Context(), it.ID, pid)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.deps.Images.Remove(p.Path, p.ThumbPath)
	s.setFlash(w, "flash.photo_removed")
	http.Redirect(w, r, "/items/"+strconv.FormatInt(it.ID, 10), http.StatusSeeOther)
}

func (s *Server) handlePhoto(w http.ResponseWriter, r *http.Request) {
	pid, ok := photoID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := s.deps.Items.Photo(r.Context(), pid)
	if errors.Is(err, items.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	path := p.Path
	if r.URL.Query().Get("size") == "thumb" {
		path = p.ThumbPath
	}
	f, err := s.deps.Images.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", p.CreatedAt, f)
}

type locationsData struct {
	Locations []items.Location
	Form      form
	Kinds     []string
}

func (s *Server) locationsPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	locs, err := s.deps.Items.Locations(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "locations", locationsData{Locations: locs, Form: f, Kinds: items.LocationKinds})
}

func (s *Server) handleLocations(w http.ResponseWriter, r *http.Request) {
	s.locationsPage(w, r, http.StatusOK, form{Values: map[string]string{"kind": "wardrobe"}, Errors: map[string]string{}})
}

func (s *Server) handleLocationCreate(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "name", "kind")
	requireFields(&f, "name")
	if !contains(items.LocationKinds, f.Value("kind")) {
		f.fail("kind", "form.error.required")
	}
	if f.HasErrors() {
		s.locationsPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	if _, err := s.deps.Items.CreateLocation(r.Context(), f.Value("name"), f.Value("kind")); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.location_created")
	http.Redirect(w, r, "/locations", http.StatusSeeOther)
}

func (s *Server) handleLocationUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	f := newForm(r, "name", "kind")
	err := s.deps.Items.UpdateLocation(r.Context(), id, f.Value("name"), f.Value("kind"))
	switch {
	case errors.Is(err, items.ErrInvalidInput):
		f.fail("name", "form.error.required")
		s.locationsPage(w, r, http.StatusUnprocessableEntity, f)
		return
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, "/locations", http.StatusSeeOther)
}

func (s *Server) handleLocationDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Items.DeleteLocation(r.Context(), id)
	switch {
	case errors.Is(err, items.ErrInUse):
		s.setFlash(w, "flash.error.location_in_use")
	case errors.Is(err, items.ErrNotFound):
		s.setFlash(w, "flash.error.not_found")
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		s.setFlash(w, "flash.location_deleted")
	}
	http.Redirect(w, r, "/locations", http.StatusSeeOther)
}
