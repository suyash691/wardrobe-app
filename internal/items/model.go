package items

import (
	"errors"
	"strings"
	"time"
)

//i18n:keys status.active status.laundry status.storage status.lent status.for_sale status.donated status.discarded status.lost
var Statuses = []string{"active", "laundry", "storage", "lent", "for_sale", "donated", "discarded", "lost"}

//i18n:keys condition.new condition.good condition.worn condition.repair
var Conditions = []string{"new", "good", "worn", "repair"}

//i18n:keys season.spring season.summer season.autumn season.winter season.all
var Seasons = []string{"spring", "summer", "autumn", "winter", "all"}

//i18n:keys color.black color.white color.grey color.beige color.brown color.red color.orange color.yellow color.green color.blue color.navy color.purple color.pink color.gold color.silver color.multi
var Colors = []string{"black", "white", "grey", "beige", "brown", "red", "orange", "yellow", "green", "blue", "navy", "purple", "pink", "gold", "silver", "multi"}

//i18n:keys location.kind.wardrobe location.kind.drawer location.kind.shelf location.kind.box location.kind.suitcase location.kind.laundry location.kind.external
var LocationKinds = []string{"wardrobe", "drawer", "shelf", "box", "suitcase", "laundry", "external"}

//i18n:keys sort.newest sort.oldest sort.name sort.price_desc sort.price_asc sort.last_worn sort.most_worn sort.cost_per_wear
var SortKeys = []string{"newest", "oldest", "name", "price_desc", "price_asc", "last_worn", "most_worn", "cost_per_wear"}

type Item struct {
	ID          int64
	Name        string
	CategoryID  int64
	OwnerID     *int64
	Brand       string
	Size        string
	Material    string
	Colors      []string
	Seasons     []string
	Condition   string
	Quantity    int
	PriceCents  *int64
	PurchasedAt *time.Time
	Store       string
	LocationID  *int64
	Status      string
	Notes       string
	Tags        []string
	CreatedBy   int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
	DeletedAt   *time.Time

	CoverPhotoID *int64
	PhotoCount   int
	WearCount    int
	LastWorn     *time.Time
}

type Photo struct {
	ID        int64
	ItemID    int64
	Path      string
	ThumbPath string
	Width     int
	Height    int
	IsCover   bool
	Sort      int
	CreatedAt time.Time
}

type Category struct {
	ID       int64
	ParentID *int64
	Key      string
	Name     string
	Sort     int
}

type Location struct {
	ID        int64
	Name      string
	Kind      string
	Sort      int
	CreatedAt time.Time
	ItemCount int
}

type Filter struct {
	Query      string
	OwnerID    *int64
	Shared     bool
	CategoryID *int64
	Color      string
	Season     string
	LocationID *int64
	Status     string
	Tag        string
	// UnwornSince keeps items whose last wear is older than the date (or
	// never worn); WornOnly drops never-worn items.
	UnwornSince *time.Time
	WornOnly    bool
	Sort        string
	Limit       int
	Offset      int
}

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	ErrInUse        = errors.New("in use")
)

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func joinList(v []string) string { return strings.Join(v, ",") }

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func NormalizeTags(raw string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range strings.Split(raw, ",") {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || seen[t] || len(t) > 40 {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}
