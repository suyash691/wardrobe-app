package backup

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/items"
)

// CSV columns, in order. Category and owner are written as the category
// key and the owner's email so the file round-trips between households.
var Columns = []string{"name", "category", "owner_email", "brand", "size", "material", "colors", "seasons", "condition", "quantity", "price", "purchased_on", "store", "location", "status", "tags", "notes"}

type Lookup struct {
	CategoryKey  map[int64]string
	CategoryByID map[string]int64
	UserEmail    map[int64]string
	UserByEmail  map[string]int64
	LocationName map[int64]string
	LocationByNm map[string]int64
}

func WriteCSV(w io.Writer, list []items.Item, lk Lookup) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(Columns); err != nil {
		return err
	}
	for _, it := range list {
		row := []string{
			it.Name, lk.CategoryKey[it.CategoryID], "", it.Brand, it.Size, it.Material,
			strings.Join(it.Colors, "|"), strings.Join(it.Seasons, "|"), it.Condition, strconv.Itoa(it.Quantity), "", "", it.Store, "", it.Status, strings.Join(it.Tags, "|"), it.Notes,
		}
		if it.OwnerID != nil {
			row[2] = lk.UserEmail[*it.OwnerID]
		}
		if it.PriceCents != nil {
			row[10] = fmt.Sprintf("%d.%02d", *it.PriceCents/100, *it.PriceCents%100)
		}
		if it.PurchasedAt != nil {
			row[11] = it.PurchasedAt.Format("2006-01-02")
		}
		if it.LocationID != nil {
			row[13] = lk.LocationName[*it.LocationID]
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

type ImportResult struct {
	Created int
	Errors  []string
}

var ErrBadHeader = errors.New("csv: unexpected header")

// ReadCSV parses rows into items. Unknown categories fall back to
// category.other; unknown owners become shared; unknown locations are
// created on demand by the caller via lk.LocationByNm. Row errors are
// collected and the rest still import.
func ReadCSV(ctx context.Context, r io.Reader, lk Lookup, createdBy int64, create func(context.Context, *items.Item) error) (*ImportResult, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	if _, ok := idx["name"]; !ok {
		return nil, ErrBadHeader
	}
	get := func(row []string, col string) string {
		i, ok := idx[col]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	res := &ImportResult{}
	for line := 2; ; line++ {
		row, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("line %d: %v", line, err))
			continue
		}
		it := &items.Item{Name: get(row, "name"), Brand: get(row, "brand"), Size: get(row, "size"), Material: get(row, "material"),
			Store: get(row, "store"), Notes: get(row, "notes"), Condition: get(row, "condition"), Status: get(row, "status"), Quantity: 1, CreatedBy: createdBy}
		it.CategoryID = lk.CategoryByID[get(row, "category")]
		if it.CategoryID == 0 {
			it.CategoryID = lk.CategoryByID["category.other"]
		}
		if email := strings.ToLower(get(row, "owner_email")); email != "" {
			if id, ok := lk.UserByEmail[email]; ok {
				it.OwnerID = &id
			}
		}
		it.Colors = splitPipe(get(row, "colors"))
		it.Seasons = splitPipe(get(row, "seasons"))
		it.Tags = items.NormalizeTags(strings.ReplaceAll(get(row, "tags"), "|", ","))
		if it.Condition == "" {
			it.Condition = "good"
		}
		if it.Status == "" {
			it.Status = "active"
		}
		if q := get(row, "quantity"); q != "" {
			if n, err := strconv.Atoi(q); err == nil {
				it.Quantity = n
			}
		}
		if p := get(row, "price"); p != "" {
			v, err := strconv.ParseFloat(strings.ReplaceAll(p, ",", "."), 64)
			if err != nil || v < 0 {
				res.Errors = append(res.Errors, fmt.Sprintf("line %d: price %q", line, p))
				continue
			}
			c := int64(v*100 + 0.5)
			it.PriceCents = &c
		}
		if d := get(row, "purchased_on"); d != "" {
			t, err := time.Parse("2006-01-02", d)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("line %d: date %q", line, d))
				continue
			}
			it.PurchasedAt = &t
		}
		if name := get(row, "location"); name != "" {
			if id, ok := lk.LocationByNm[strings.ToLower(name)]; ok {
				it.LocationID = &id
			}
		}
		if err := create(ctx, it); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("line %d: %v", line, err))
			continue
		}
		res.Created++
	}
	return res, nil
}

func splitPipe(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, "|") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}
