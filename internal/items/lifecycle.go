package items

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const TrashRetention = 30 * 24 * time.Hour

func (s *Service) Trash(ctx context.Context) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.deleted_at IS NOT NULL ORDER BY i.deleted_at DESC, i.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

func (s *Service) Restore(ctx context.Context, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE items SET deleted_at = NULL, updated_at = ? WHERE id = ? AND deleted_at IS NOT NULL`, ts(s.clock.Now()), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		it, err := scanItem(tx.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.id = ?`, id))
		if err != nil {
			return err
		}
		return s.syncTagsAndIndex(ctx, tx, it)
	})
}

// Purge hard-deletes one trashed item and returns its photo paths so the
// caller can unlink the files.
func (s *Service) Purge(ctx context.Context, id int64) ([]string, error) {
	paths, err := s.photoPaths(ctx, id)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM items WHERE id = ? AND deleted_at IS NOT NULL`, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return paths, nil
}

// PurgeExpired removes everything trashed before the retention cutoff.
func (s *Service) PurgeExpired(ctx context.Context) ([]string, error) {
	cutoff := ts(s.clock.Now().Add(-TrashRetention))
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM items WHERE deleted_at IS NOT NULL AND deleted_at < ?`, cutoff)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var all []string
	for _, id := range ids {
		paths, err := s.Purge(ctx, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return all, err
		}
		all = append(all, paths...)
	}
	return all, nil
}

func (s *Service) photoPaths(ctx context.Context, itemID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, thumb_path FROM item_photos WHERE item_id = ?
		UNION ALL SELECT receipt_path, receipt_thumb FROM purchases WHERE item_id = ? AND receipt_path != ''`, itemID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return nil, err
		}
		out = append(out, a, b)
	}
	return out, rows.Err()
}

//i18n:keys care.wash.cold care.wash.warm care.wash.hot care.wash.hand care.wash.no care.bleach.yes care.bleach.no care.dry.tumble care.dry.line care.dry.flat care.dry.no_tumble care.iron.low care.iron.medium care.iron.high care.iron.no care.dry_clean.yes care.dry_clean.no
var CareOptions = map[string][]string{
	"wash":      {"cold", "warm", "hot", "hand", "no"},
	"bleach":    {"yes", "no"},
	"dry":       {"tumble", "line", "flat", "no_tumble"},
	"iron":      {"low", "medium", "high", "no"},
	"dry_clean": {"yes", "no"},
}

//i18n:keys care.wash care.bleach care.dry care.iron care.dry_clean
var CareFields = []string{"wash", "bleach", "dry", "iron", "dry_clean"}

type Care struct {
	ItemID   int64
	Wash     string
	Bleach   string
	Dry      string
	Iron     string
	DryClean string
	Notes    string
}

func (c Care) Get(field string) string {
	switch field {
	case "wash":
		return c.Wash
	case "bleach":
		return c.Bleach
	case "dry":
		return c.Dry
	case "iron":
		return c.Iron
	case "dry_clean":
		return c.DryClean
	}
	return ""
}

func (c Care) Empty() bool {
	return c.Wash == "" && c.Bleach == "" && c.Dry == "" && c.Iron == "" && c.DryClean == "" && c.Notes == ""
}

func (s *Service) Care(ctx context.Context, itemID int64) (*Care, error) {
	c := Care{ItemID: itemID}
	err := s.db.QueryRowContext(ctx, `SELECT wash, bleach, dry, iron, dry_clean, notes FROM care WHERE item_id = ?`, itemID).
		Scan(&c.Wash, &c.Bleach, &c.Dry, &c.Iron, &c.DryClean, &c.Notes)
	if errors.Is(err, sql.ErrNoRows) {
		return &c, nil
	}
	return &c, err
}

func (s *Service) SetCare(ctx context.Context, c Care) error {
	for _, f := range CareFields {
		if v := c.Get(f); v != "" && !contains(CareOptions[f], v) {
			return fmt.Errorf("%w: %s", ErrInvalidInput, f)
		}
	}
	if _, err := s.Get(ctx, c.ItemID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO care (item_id, wash, bleach, dry, iron, dry_clean, notes) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id) DO UPDATE SET wash=excluded.wash, bleach=excluded.bleach, dry=excluded.dry, iron=excluded.iron, dry_clean=excluded.dry_clean, notes=excluded.notes`,
		c.ItemID, c.Wash, c.Bleach, c.Dry, c.Iron, c.DryClean, strings.TrimSpace(c.Notes))
	return err
}

type Repair struct {
	ID          int64
	ItemID      int64
	DoneOn      time.Time
	Description string
	CostCents   *int64
	CreatedBy   int64
	CreatedAt   time.Time
}

func (s *Service) AddRepair(ctx context.Context, r *Repair) error {
	r.Description = strings.TrimSpace(r.Description)
	if r.Description == "" || len(r.Description) > 500 {
		return fmt.Errorf("%w: description", ErrInvalidInput)
	}
	if r.CostCents != nil && *r.CostCents < 0 {
		return fmt.Errorf("%w: cost", ErrInvalidInput)
	}
	if _, err := s.Get(ctx, r.ItemID); err != nil {
		return err
	}
	r.CreatedAt = s.clock.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO repairs (item_id, done_on, description, cost_cents, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		r.ItemID, r.DoneOn.Format(dateLayout), r.Description, r.CostCents, r.CreatedBy, ts(r.CreatedAt))
	if err != nil {
		return err
	}
	r.ID, err = res.LastInsertId()
	return err
}

func (s *Service) Repairs(ctx context.Context, itemID int64) ([]Repair, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, item_id, done_on, description, cost_cents, created_by, created_at FROM repairs WHERE item_id = ? ORDER BY done_on DESC, id DESC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repair
	for rows.Next() {
		var r Repair
		var done, created string
		var cost sql.NullInt64
		if err := rows.Scan(&r.ID, &r.ItemID, &done, &r.Description, &cost, &r.CreatedBy, &created); err != nil {
			return nil, err
		}
		if cost.Valid {
			r.CostCents = &cost.Int64
		}
		if r.DoneOn, err = time.Parse(dateLayout, done); err != nil {
			return nil, err
		}
		if r.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) DeleteRepair(ctx context.Context, itemID, id int64) error {
	return s.deleteRow(ctx, `DELETE FROM repairs WHERE id = ? AND item_id = ?`, id, itemID)
}

func (s *Service) deleteRow(ctx context.Context, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type Loan struct {
	ID         int64
	ItemID     int64
	ItemName   string
	Borrower   string
	LentOn     time.Time
	DueOn      *time.Time
	ReturnedOn *time.Time
	Notes      string
	CreatedBy  int64
	CreatedAt  time.Time
}

func (l Loan) Overdue(today time.Time) bool {
	return l.ReturnedOn == nil && l.DueOn != nil && today.After(*l.DueOn)
}

// Lend opens a loan and moves the item to status "lent".
func (s *Service) Lend(ctx context.Context, l *Loan) error {
	l.Borrower = strings.TrimSpace(l.Borrower)
	if l.Borrower == "" || len(l.Borrower) > 80 {
		return fmt.Errorf("%w: borrower", ErrInvalidInput)
	}
	if l.DueOn != nil && l.DueOn.Before(l.LentOn) {
		return fmt.Errorf("%w: due", ErrInvalidInput)
	}
	if _, err := s.Get(ctx, l.ItemID); err != nil {
		return err
	}
	l.CreatedAt = s.clock.Now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM loans WHERE item_id = ? AND returned_on IS NULL`, l.ItemID).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return ErrInUse
		}
		var due any
		if l.DueOn != nil {
			due = l.DueOn.Format(dateLayout)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO loans (item_id, borrower, lent_on, due_on, notes, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			l.ItemID, l.Borrower, l.LentOn.Format(dateLayout), due, strings.TrimSpace(l.Notes), l.CreatedBy, ts(l.CreatedAt))
		if err != nil {
			return err
		}
		if l.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = 'lent', updated_at = ? WHERE id = ?`, ts(l.CreatedAt), l.ItemID)
		return err
	})
}

// Return closes the open loan and puts the item back in use.
func (s *Service) Return(ctx context.Context, itemID int64, on time.Time) error {
	now := s.clock.Now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE loans SET returned_on = ? WHERE item_id = ? AND returned_on IS NULL`, on.Format(dateLayout), itemID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = 'active', updated_at = ? WHERE id = ? AND status = 'lent'`, ts(now), itemID)
		return err
	})
}

const loanCols = `l.id, l.item_id, i.name, l.borrower, l.lent_on, l.due_on, l.returned_on, l.notes, l.created_by, l.created_at`

func scanLoan(r scanner) (*Loan, error) {
	var l Loan
	var lent, created string
	var due, returned sql.NullString
	if err := r.Scan(&l.ID, &l.ItemID, &l.ItemName, &l.Borrower, &lent, &due, &returned, &l.Notes, &l.CreatedBy, &created); err != nil {
		return nil, err
	}
	var err error
	if l.LentOn, err = time.Parse(dateLayout, lent); err != nil {
		return nil, err
	}
	if l.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	if due.Valid {
		t, err := time.Parse(dateLayout, due.String)
		if err != nil {
			return nil, err
		}
		l.DueOn = &t
	}
	if returned.Valid {
		t, err := time.Parse(dateLayout, returned.String)
		if err != nil {
			return nil, err
		}
		l.ReturnedOn = &t
	}
	return &l, nil
}

func (s *Service) Loans(ctx context.Context, itemID int64) ([]Loan, error) {
	return s.loans(ctx, `WHERE l.item_id = ? ORDER BY l.lent_on DESC, l.id DESC`, itemID)
}

func (s *Service) OpenLoans(ctx context.Context) ([]Loan, error) {
	return s.loans(ctx, `WHERE l.returned_on IS NULL AND i.deleted_at IS NULL ORDER BY COALESCE(l.due_on, '9999') , l.lent_on`)
}

func (s *Service) loans(ctx context.Context, tail string, args ...any) ([]Loan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+loanCols+` FROM loans l JOIN items i ON i.id = l.item_id `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Loan
	for rows.Next() {
		l, err := scanLoan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

//i18n:keys disposal.sold disposal.donated disposal.discarded disposal.lost
var DisposalKinds = []string{"sold", "donated", "discarded", "lost"}

// A sold item has left the wardrobe like a discarded one; "for_sale" is
// the status while it is still listed.
var disposalStatus = map[string]string{"sold": "discarded", "donated": "donated", "discarded": "discarded", "lost": "lost"}

type Disposal struct {
	ID          int64
	ItemID      int64
	Kind        string
	DoneOn      time.Time
	AmountCents *int64
	Recipient   string
	Notes       string
	CreatedBy   int64
	CreatedAt   time.Time
}

// Dispose records how an item left the wardrobe and sets its status to
// match. The item stays visible (filtered by status) so history survives.
func (s *Service) Dispose(ctx context.Context, d *Disposal) error {
	if !contains(DisposalKinds, d.Kind) {
		return fmt.Errorf("%w: kind", ErrInvalidInput)
	}
	if d.AmountCents != nil && *d.AmountCents < 0 {
		return fmt.Errorf("%w: amount", ErrInvalidInput)
	}
	if _, err := s.Get(ctx, d.ItemID); err != nil {
		return err
	}
	d.CreatedAt = s.clock.Now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO disposals (item_id, kind, done_on, amount_cents, recipient, notes, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(item_id) DO UPDATE SET kind=excluded.kind, done_on=excluded.done_on, amount_cents=excluded.amount_cents, recipient=excluded.recipient, notes=excluded.notes`,
			d.ItemID, d.Kind, d.DoneOn.Format(dateLayout), d.AmountCents, strings.TrimSpace(d.Recipient), strings.TrimSpace(d.Notes), d.CreatedBy, ts(d.CreatedAt))
		if err != nil {
			return err
		}
		d.ID, _ = res.LastInsertId()
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = ?, location_id = NULL, updated_at = ? WHERE id = ?`, disposalStatus[d.Kind], ts(d.CreatedAt), d.ItemID)
		return err
	})
}

func (s *Service) Disposal(ctx context.Context, itemID int64) (*Disposal, error) {
	var d Disposal
	var done, created string
	var amount sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id, item_id, kind, done_on, amount_cents, recipient, notes, created_by, created_at FROM disposals WHERE item_id = ?`, itemID).
		Scan(&d.ID, &d.ItemID, &d.Kind, &done, &amount, &d.Recipient, &d.Notes, &d.CreatedBy, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if amount.Valid {
		d.AmountCents = &amount.Int64
	}
	if d.DoneOn, err = time.Parse(dateLayout, done); err != nil {
		return nil, err
	}
	if d.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	return &d, nil
}

// UndoDisposal removes the record and returns the item to use.
func (s *Service) UndoDisposal(ctx context.Context, itemID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM disposals WHERE item_id = ?`, itemID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE items SET status = 'active', updated_at = ? WHERE id = ?`, ts(s.clock.Now()), itemID)
		return err
	})
}

type Purchase struct {
	ItemID        int64
	ReceiptPath   string
	ReceiptThumb  string
	ReturnBy      *time.Time
	WarrantyUntil *time.Time
	Notes         string
}

func (s *Service) Purchase(ctx context.Context, itemID int64) (*Purchase, error) {
	p := Purchase{ItemID: itemID}
	var ret, war sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT receipt_path, receipt_thumb, return_by, warranty_until, notes FROM purchases WHERE item_id = ?`, itemID).
		Scan(&p.ReceiptPath, &p.ReceiptThumb, &ret, &war, &p.Notes)
	if errors.Is(err, sql.ErrNoRows) {
		return &p, nil
	}
	if err != nil {
		return nil, err
	}
	if ret.Valid {
		t, err := time.Parse(dateLayout, ret.String)
		if err != nil {
			return nil, err
		}
		p.ReturnBy = &t
	}
	if war.Valid {
		t, err := time.Parse(dateLayout, war.String)
		if err != nil {
			return nil, err
		}
		p.WarrantyUntil = &t
	}
	return &p, nil
}

func (s *Service) SetPurchase(ctx context.Context, p Purchase) error {
	if _, err := s.Get(ctx, p.ItemID); err != nil {
		return err
	}
	var ret, war any
	if p.ReturnBy != nil {
		ret = p.ReturnBy.Format(dateLayout)
	}
	if p.WarrantyUntil != nil {
		war = p.WarrantyUntil.Format(dateLayout)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO purchases (item_id, receipt_path, receipt_thumb, return_by, warranty_until, notes) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id) DO UPDATE SET receipt_path = CASE WHEN excluded.receipt_path = '' THEN purchases.receipt_path ELSE excluded.receipt_path END,
		receipt_thumb = CASE WHEN excluded.receipt_thumb = '' THEN purchases.receipt_thumb ELSE excluded.receipt_thumb END,
		return_by=excluded.return_by, warranty_until=excluded.warranty_until, notes=excluded.notes`,
		p.ItemID, p.ReceiptPath, p.ReceiptThumb, ret, war, strings.TrimSpace(p.Notes))
	return err
}

// ReturnDeadlines lists items whose return window ends within days of today.
func (s *Service) ReturnDeadlines(ctx context.Context, today time.Time, days int) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i JOIN purchases p ON p.item_id = i.id
		WHERE i.deleted_at IS NULL AND p.return_by IS NOT NULL AND p.return_by >= ? AND p.return_by <= ? ORDER BY p.return_by`,
		today.Format(dateLayout), today.AddDate(0, 0, days).Format(dateLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}
