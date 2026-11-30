package http

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
)

func itemPath(id int64) string { return "/items/" + strconv.FormatInt(id, 10) }

func parseDate(s string) (*time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, true
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return nil, false
	}
	return &t, true
}

type trashData struct {
	Items   []items.Item
	Lookups lookups
	Days    int
}

//i18n:keys flash.item_restored flash.item_purged flash.trash_emptied
func (s *Server) handleTrash(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Items.Trash(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "trash", trashData{Items: list, Lookups: l, Days: int(items.TrashRetention.Hours() / 24)})
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Items.Restore(r.Context(), id)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.record(r, "restore", "item", id, "")
	s.setFlash(w, "flash.item_restored")
	http.Redirect(w, r, itemPath(id), http.StatusSeeOther)
}

func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	paths, err := s.deps.Items.Purge(r.Context(), id)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.deps.Images.Remove(paths...)
	s.setFlash(w, "flash.item_purged")
	http.Redirect(w, r, "/trash", http.StatusSeeOther)
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Items.Trash(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, it := range list {
		paths, err := s.deps.Items.Purge(r.Context(), it.ID)
		if err != nil && !errors.Is(err, items.ErrNotFound) {
			s.serverError(w, r, err)
			return
		}
		s.deps.Images.Remove(paths...)
	}
	s.setFlash(w, "flash.trash_emptied")
	http.Redirect(w, r, "/trash", http.StatusSeeOther)
}

//i18n:keys flash.care_saved flash.repair_added flash.repair_removed flash.lent flash.returned flash.error.already_lent flash.disposed flash.disposal_undone flash.purchase_saved form.error.borrower form.error.due_before_lent form.error.amount
func (s *Server) handleCare(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	c := items.Care{ItemID: it.ID, Wash: r.PostFormValue("wash"), Bleach: r.PostFormValue("bleach"), Dry: r.PostFormValue("dry"),
		Iron: r.PostFormValue("iron"), DryClean: r.PostFormValue("dry_clean"), Notes: r.PostFormValue("care_notes")}
	err := s.deps.Items.SetCare(r.Context(), c)
	switch {
	case errors.Is(err, items.ErrInvalidInput):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.care_saved")
	http.Redirect(w, r, itemPath(it.ID)+"#care", http.StatusSeeOther)
}

func (s *Server) handleRepairAdd(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	f := newForm(r, "description", "done_on", "cost")
	requireFields(&f, "description")
	done, ok := parseDate(f.Value("done_on"))
	if !ok {
		f.fail("done_on", "form.error.date")
	}
	if done == nil {
		d := s.today()
		done = &d
	}
	rep := &items.Repair{ItemID: it.ID, DoneOn: *done, Description: f.Value("description"), CreatedBy: currentUser(r.Context()).ID}
	if p := f.Value("cost"); p != "" {
		cents, ok := parseMoney(p)
		if !ok {
			f.fail("cost", "form.error.price")
		}
		rep.CostCents = &cents
	}
	if !f.HasErrors() {
		if err := s.deps.Items.AddRepair(r.Context(), rep); err != nil && !errors.Is(err, items.ErrInvalidInput) {
			s.serverError(w, r, err)
			return
		} else if err != nil {
			f.fail("description", "form.error.required")
		}
	}
	if f.HasErrors() {
		s.renderItemWithErrors(w, r, it, "repair", f)
		return
	}
	s.setFlash(w, "flash.repair_added")
	http.Redirect(w, r, itemPath(it.ID)+"#repairs", http.StatusSeeOther)
}

func (s *Server) handleRepairDelete(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	rid, err := strconv.ParseInt(chi.URLParam(r, "rid"), 10, 64)
	if err != nil {
		s.handleNotFound(w, r)
		return
	}
	err = s.deps.Items.DeleteRepair(r.Context(), it.ID, rid)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.repair_removed")
	http.Redirect(w, r, itemPath(it.ID)+"#repairs", http.StatusSeeOther)
}

func (s *Server) handleLend(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	f := newForm(r, "borrower", "lent_on", "due_on", "loan_notes")
	requireFields(&f, "borrower")
	lent, ok := parseDate(f.Value("lent_on"))
	if !ok {
		f.fail("lent_on", "form.error.date")
	}
	if lent == nil {
		d := s.today()
		lent = &d
	}
	due, ok := parseDate(f.Value("due_on"))
	if !ok {
		f.fail("due_on", "form.error.date")
	}
	if !f.HasErrors() {
		err := s.deps.Items.Lend(r.Context(), &items.Loan{ItemID: it.ID, Borrower: f.Value("borrower"), LentOn: *lent, DueOn: due, Notes: f.Value("loan_notes"), CreatedBy: currentUser(r.Context()).ID})
		switch {
		case errors.Is(err, items.ErrInUse):
			s.setFlash(w, "flash.error.already_lent")
			http.Redirect(w, r, itemPath(it.ID)+"#loans", http.StatusSeeOther)
			return
		case errors.Is(err, items.ErrInvalidInput):
			if strings.HasSuffix(err.Error(), "due") {
				f.fail("due_on", "form.error.due_before_lent")
			} else {
				f.fail("borrower", "form.error.borrower")
			}
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.renderItemWithErrors(w, r, it, "loan", f)
		return
	}
	s.record(r, "lend", "item", it.ID, it.Name+" → "+f.Value("borrower"))
	s.setFlash(w, "flash.lent")
	http.Redirect(w, r, itemPath(it.ID)+"#loans", http.StatusSeeOther)
}

func (s *Server) handleReturn(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	on, ok := parseDate(r.PostFormValue("returned_on"))
	if !ok {
		s.setFlash(w, "flash.error.date")
		http.Redirect(w, r, itemPath(it.ID)+"#loans", http.StatusSeeOther)
		return
	}
	if on == nil {
		d := s.today()
		on = &d
	}
	err := s.deps.Items.Return(r.Context(), it.ID, *on)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.record(r, "return", "item", it.ID, it.Name)
	s.setFlash(w, "flash.returned")
	http.Redirect(w, r, backTo(r, itemPath(it.ID)+"#loans"), http.StatusSeeOther)
}

func (s *Server) handleDispose(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	f := newForm(r, "kind", "done_on", "amount", "recipient", "disposal_notes")
	if !contains(items.DisposalKinds, f.Value("kind")) {
		f.fail("kind", "form.error.required")
	}
	done, ok := parseDate(f.Value("done_on"))
	if !ok {
		f.fail("done_on", "form.error.date")
	}
	if done == nil {
		d := s.today()
		done = &d
	}
	d := &items.Disposal{ItemID: it.ID, Kind: f.Value("kind"), DoneOn: *done, Recipient: f.Value("recipient"), Notes: f.Value("disposal_notes"), CreatedBy: currentUser(r.Context()).ID}
	if a := f.Value("amount"); a != "" {
		cents, ok := parseMoney(a)
		if !ok {
			f.fail("amount", "form.error.amount")
		}
		d.AmountCents = &cents
	}
	if !f.HasErrors() {
		if err := s.deps.Items.Dispose(r.Context(), d); err != nil {
			if errors.Is(err, items.ErrInvalidInput) {
				f.fail("kind", "form.error.required")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.renderItemWithErrors(w, r, it, "disposal", f)
		return
	}
	s.record(r, "dispose", "item", it.ID, it.Name+" · "+d.Kind)
	s.setFlash(w, "flash.disposed")
	http.Redirect(w, r, itemPath(it.ID), http.StatusSeeOther)
}

func (s *Server) handleUndoDisposal(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	err := s.deps.Items.UndoDisposal(r.Context(), it.ID)
	switch {
	case errors.Is(err, items.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.disposal_undone")
	http.Redirect(w, r, itemPath(it.ID), http.StatusSeeOther)
}

func (s *Server) handlePurchase(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	f := newForm(r, "return_by", "warranty_until", "purchase_notes")
	ret, ok1 := parseDate(f.Value("return_by"))
	war, ok2 := parseDate(f.Value("warranty_until"))
	if !ok1 {
		f.fail("return_by", "form.error.date")
	}
	if !ok2 {
		f.fail("warranty_until", "form.error.date")
	}
	p := items.Purchase{ItemID: it.ID, ReturnBy: ret, WarrantyUntil: war, Notes: f.Value("purchase_notes")}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["receipt"] {
			if fh.Size == 0 {
				continue
			}
			file, err := fh.Open()
			if err != nil {
				f.fail("receipt", "form.error.photo_invalid")
				break
			}
			raw, _, _ := auth.NewToken()
			res, err := s.deps.Images.Save(file, "receipts/"+strconv.FormatInt(it.ID, 10), raw[:16])
			_ = file.Close()
			switch {
			case errors.Is(err, images.ErrTooLarge):
				f.fail("receipt", "form.error.photo_too_large")
			case err != nil:
				f.fail("receipt", "form.error.photo_invalid")
			default:
				old, _ := s.deps.Items.Purchase(r.Context(), it.ID)
				if old != nil && old.ReceiptPath != "" {
					s.deps.Images.Remove(old.ReceiptPath, old.ReceiptThumb)
				}
				p.ReceiptPath, p.ReceiptThumb = res.Path, res.ThumbPath
			}
			break
		}
	}
	if !f.HasErrors() {
		if err := s.deps.Items.SetPurchase(r.Context(), p); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.renderItemWithErrors(w, r, it, "purchase", f)
		return
	}
	s.setFlash(w, "flash.purchase_saved")
	http.Redirect(w, r, itemPath(it.ID)+"#purchase", http.StatusSeeOther)
}

func (s *Server) handleReceipt(w http.ResponseWriter, r *http.Request) {
	it, ok := s.loadItem(w, r)
	if !ok {
		return
	}
	p, err := s.deps.Items.Purchase(r.Context(), it.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	path := p.ReceiptPath
	if r.URL.Query().Get("size") == "thumb" {
		path = p.ReceiptThumb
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
	http.ServeContent(w, r, "", it.UpdatedAt, f)
}

type loansData struct {
	Loans   []items.Loan
	Today   time.Time
	Lookups lookups
}

func (s *Server) handleLoans(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Items.OpenLoans(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "loans", loansData{Loans: list, Today: s.today(), Lookups: l})
}
