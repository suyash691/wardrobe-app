package items

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newService(t *testing.T) (*Service, *clock.Fake, *sql.DB) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, u := range []string{"ana", "bo"} {
		if _, err := conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES (?, ?, 'member', 'x', ?, ?)`, u+"@example.com", u, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	clk := clock.NewFake(t0)
	return NewService(conn, clk), clk, conn
}

func ptr[T any](v T) *T { return &v }

func sample(name string) *Item {
	return &Item{Name: name, CategoryID: 11, OwnerID: ptr(int64(1)), Brand: "Uniqlo", Colors: []string{"black"}, Seasons: []string{"all"},
		Condition: "good", Quantity: 1, Status: "active", Tags: []string{"basic"}, CreatedBy: 1}
}

func TestCreateGetUpdateDelete(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()

	it := sample(" Black tee ")
	it.PriceCents = ptr(int64(1999))
	it.PurchasedAt = ptr(time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC))
	it.Tags = []string{"basic", "Summer "}
	if err := s.Create(ctx, it); err != nil {
		t.Fatal(err)
	}
	if it.ID == 0 || it.Name != "Black tee" || !it.CreatedAt.Equal(t0) {
		t.Errorf("created = %+v", it)
	}

	got, err := s.Get(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Black tee" || *got.OwnerID != 1 || *got.PriceCents != 1999 || !got.PurchasedAt.Equal(*it.PurchasedAt) ||
		len(got.Colors) != 1 || got.Colors[0] != "black" || got.Seasons[0] != "all" || got.PhotoCount != 0 || got.CoverPhotoID != nil {
		t.Errorf("get = %+v", got)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "basic" || got.Tags[1] != "Summer " {
		t.Errorf("tags = %v", got.Tags)
	}

	clk.Advance(time.Hour)
	got.Name = "Black t-shirt"
	got.OwnerID = nil
	got.Tags = []string{"basic"}
	got.PriceCents = nil
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Get(ctx, it.ID)
	if again.Name != "Black t-shirt" || again.OwnerID != nil || again.PriceCents != nil || len(again.Tags) != 1 || !again.UpdatedAt.Equal(t0.Add(time.Hour)) || !again.CreatedAt.Equal(t0) {
		t.Errorf("updated = %+v", again)
	}

	if err := s.Delete(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, it.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get deleted: %v", err)
	}
	if err := s.Delete(ctx, it.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("double delete: %v", err)
	}
	if err := s.Update(ctx, again); !errors.Is(err, ErrNotFound) {
		t.Errorf("update deleted: %v", err)
	}
	if _, _, err := s.List(ctx, Filter{Query: "shirt"}); err != nil {
		t.Fatal(err)
	}
	list, n, _ := s.List(ctx, Filter{Query: "shirt"})
	if n != 0 || len(list) != 0 {
		t.Error("deleted item still searchable")
	}
}

func TestValidate(t *testing.T) {
	s, _, _ := newService(t)
	bad := map[string]func(*Item){
		"blank name":    func(i *Item) { i.Name = "  " },
		"long name":     func(i *Item) { i.Name = string(make([]byte, 121)) },
		"no category":   func(i *Item) { i.CategoryID = 0 },
		"status":        func(i *Item) { i.Status = "gone" },
		"condition":     func(i *Item) { i.Condition = "meh" },
		"quantity zero": func(i *Item) { i.Quantity = 0 },
		"quantity huge": func(i *Item) { i.Quantity = 1000 },
		"price":         func(i *Item) { i.PriceCents = ptr(int64(-1)) },
		"color":         func(i *Item) { i.Colors = []string{"teal"} },
		"season":        func(i *Item) { i.Seasons = []string{"monsoon"} },
	}
	for name, mutate := range bad {
		it := sample("x")
		mutate(it)
		if err := s.Create(context.Background(), it); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	it := sample("x")
	it.CategoryID = 9999
	if err := s.Create(context.Background(), it); err == nil {
		t.Error("unknown category accepted")
	}
}

func seed(t *testing.T, s *Service) {
	t.Helper()
	ctx := context.Background()
	loc, err := s.CreateLocation(ctx, "Wardrobe", "wardrobe")
	if err != nil {
		t.Fatal(err)
	}
	rows := []*Item{
		{Name: "Black tee", CategoryID: 11, OwnerID: ptr(int64(1)), Brand: "Uniqlo", Colors: []string{"black"}, Seasons: []string{"all"}, Status: "active", LocationID: &loc.ID, Tags: []string{"basic"}, PriceCents: ptr(int64(1500))},
		{Name: "Blue jeans", CategoryID: 17, OwnerID: ptr(int64(1)), Brand: "Levi's", Colors: []string{"blue"}, Seasons: []string{"all"}, Status: "laundry", Tags: []string{"denim"}, PriceCents: ptr(int64(9000))},
		{Name: "Red summer dress", CategoryID: 3, OwnerID: ptr(int64(2)), Brand: "Zara", Colors: []string{"red"}, Seasons: []string{"summer"}, Status: "active", Notes: "wedding guest"},
		{Name: "Shared umbrella", CategoryID: 6, Colors: []string{"black", "white"}, Seasons: []string{"autumn", "winter"}, Status: "active", Store: "Dunnes"},
		{Name: "Café apron", CategoryID: 10, OwnerID: ptr(int64(2)), Status: "storage", PriceCents: ptr(int64(500))},
	}
	for _, it := range rows {
		it.Condition, it.Quantity, it.CreatedBy = "good", 1, 1
		if err := s.Create(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
}

func names(list []Item) []string {
	out := make([]string, len(list))
	for i, it := range list {
		out[i] = it.Name
	}
	return out
}

func TestList(t *testing.T) {
	s, _, _ := newService(t)
	seed(t, s)
	ctx := context.Background()
	locs, _ := s.Locations(ctx)

	cases := []struct {
		name  string
		f     Filter
		want  []string
		total int
	}{
		{"all newest", Filter{}, []string{"Café apron", "Shared umbrella", "Red summer dress", "Blue jeans", "Black tee"}, 5},
		{"oldest", Filter{Sort: "oldest"}, []string{"Black tee", "Blue jeans", "Red summer dress", "Shared umbrella", "Café apron"}, 5},
		{"by name", Filter{Sort: "name"}, []string{"Black tee", "Blue jeans", "Café apron", "Red summer dress", "Shared umbrella"}, 5},
		{"price desc nulls last", Filter{Sort: "price_desc"}, []string{"Blue jeans", "Black tee", "Café apron", "Red summer dress", "Shared umbrella"}, 5},
		{"price asc", Filter{Sort: "price_asc"}, []string{"Café apron", "Black tee", "Blue jeans", "Red summer dress", "Shared umbrella"}, 5},
		{"owner 1", Filter{OwnerID: ptr(int64(1))}, []string{"Blue jeans", "Black tee"}, 2},
		{"shared", Filter{Shared: true}, []string{"Shared umbrella"}, 1},
		{"category parent", Filter{CategoryID: ptr(int64(1))}, []string{"Black tee"}, 1},
		{"category leaf", Filter{CategoryID: ptr(int64(17))}, []string{"Blue jeans"}, 1},
		{"color black", Filter{Color: "black"}, []string{"Shared umbrella", "Black tee"}, 2},
		{"color white second in list", Filter{Color: "white"}, []string{"Shared umbrella"}, 1},
		{"season winter", Filter{Season: "winter"}, []string{"Shared umbrella"}, 1},
		{"location", Filter{LocationID: &locs[0].ID}, []string{"Black tee"}, 1},
		{"status laundry", Filter{Status: "laundry"}, []string{"Blue jeans"}, 1},
		{"tag", Filter{Tag: "denim"}, []string{"Blue jeans"}, 1},
		{"search name prefix", Filter{Query: "bla"}, []string{"Black tee"}, 1},
		{"search brand", Filter{Query: "levi"}, []string{"Blue jeans"}, 1},
		{"search notes", Filter{Query: "wedding"}, []string{"Red summer dress"}, 1},
		{"search store", Filter{Query: "dunnes"}, []string{"Shared umbrella"}, 1},
		{"search tag", Filter{Query: "basic"}, []string{"Black tee"}, 1},
		{"search diacritics", Filter{Query: "cafe"}, []string{"Café apron"}, 1},
		{"search two words", Filter{Query: "red dress"}, []string{"Red summer dress"}, 1},
		{"search quotes safe", Filter{Query: `"unbalanced OR x`}, nil, 0},
		{"search none", Filter{Query: "zzz"}, nil, 0},
		{"combined", Filter{OwnerID: ptr(int64(2)), Status: "active"}, []string{"Red summer dress"}, 1},
		{"paged", Filter{Sort: "name", Limit: 2, Offset: 2}, []string{"Café apron", "Red summer dress"}, 5},
		{"unknown sort", Filter{Sort: "random"}, []string{"Café apron", "Shared umbrella", "Red summer dress", "Blue jeans", "Black tee"}, 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list, total, err := s.List(ctx, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			got := names(list)
			if total != tc.total || len(got) != len(tc.want) {
				t.Fatalf("got %v (total %d), want %v (total %d)", got, total, tc.want, tc.total)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("got %v, want %v", got, tc.want)
					break
				}
			}
		})
	}

	n, err := s.Count(ctx)
	if err != nil || n != 5 {
		t.Errorf("count = %d %v", n, err)
	}
	tags, _ := s.Tags(ctx)
	if len(tags) != 2 || tags[0] != "basic" || tags[1] != "denim" {
		t.Errorf("tags = %v", tags)
	}
}

func TestDuplicate(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Tee")
	if err := s.Create(ctx, it); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPhoto(ctx, &Photo{ItemID: it.ID, Path: "a.jpg", ThumbPath: "a_t.jpg", Width: 1, Height: 1}); err != nil {
		t.Fatal(err)
	}
	dup, err := s.Duplicate(ctx, it.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID == it.ID || dup.Name != "Tee" || dup.CreatedBy != 2 || dup.PhotoCount != 0 || len(dup.Tags) != 1 {
		t.Errorf("dup = %+v", dup)
	}
	if _, err := s.Duplicate(ctx, 999, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestLocations(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	if _, err := s.CreateLocation(ctx, " ", "drawer"); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank name")
	}
	if _, err := s.CreateLocation(ctx, "x", "attic"); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad kind")
	}
	loc, err := s.CreateLocation(ctx, " Top drawer ", "drawer")
	if err != nil || loc.Name != "Top drawer" || loc.ID == 0 {
		t.Fatalf("%+v %v", loc, err)
	}
	if err := s.UpdateLocation(ctx, loc.ID, "Sock drawer", "drawer"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateLocation(ctx, loc.ID, "", "drawer"); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank update")
	}
	if err := s.UpdateLocation(ctx, loc.ID, "x", "nope"); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad kind update")
	}
	if err := s.UpdateLocation(ctx, 999, "x", "drawer"); !errors.Is(err, ErrNotFound) {
		t.Error("missing update")
	}
	it := sample("Socks")
	it.LocationID = &loc.ID
	if err := s.Create(ctx, it); err != nil {
		t.Fatal(err)
	}
	locs, _ := s.Locations(ctx)
	if len(locs) != 1 || locs[0].Name != "Sock drawer" || locs[0].ItemCount != 1 {
		t.Errorf("locations = %+v", locs)
	}
	if err := s.DeleteLocation(ctx, loc.ID); !errors.Is(err, ErrInUse) {
		t.Errorf("in use: %v", err)
	}
	_ = s.Delete(ctx, it.ID)
	if err := s.DeleteLocation(ctx, loc.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLocation(ctx, loc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("double delete: %v", err)
	}
}

func TestPhotos(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Tee")
	_ = s.Create(ctx, it)

	if err := s.AddPhoto(ctx, &Photo{ItemID: 999, Path: "x", ThumbPath: "y"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("photo on missing item: %v", err)
	}
	p1 := &Photo{ItemID: it.ID, Path: "1.jpg", ThumbPath: "1t.jpg", Width: 10, Height: 20}
	p2 := &Photo{ItemID: it.ID, Path: "2.jpg", ThumbPath: "2t.jpg", Width: 10, Height: 20}
	if err := s.AddPhoto(ctx, p1); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPhoto(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if !p1.IsCover || p2.IsCover || p2.Sort != 1 {
		t.Errorf("cover/sort: %+v %+v", p1, p2)
	}
	got, _ := s.Get(ctx, it.ID)
	if got.PhotoCount != 2 || *got.CoverPhotoID != p1.ID {
		t.Errorf("item photo summary: %+v", got)
	}

	if err := s.SetCover(ctx, it.ID, p2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCover(ctx, it.ID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("cover missing: %v", err)
	}
	photos, _ := s.Photos(ctx, it.ID)
	if len(photos) != 2 || photos[0].ID != p2.ID || !photos[0].IsCover || photos[1].IsCover {
		t.Errorf("photos = %+v", photos)
	}
	p, err := s.Photo(ctx, p2.ID)
	if err != nil || p.Width != 10 {
		t.Errorf("photo = %+v %v", p, err)
	}
	if _, err := s.Photo(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Error("missing photo")
	}

	if _, err := s.DeletePhoto(ctx, it.ID+1, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Error("delete via wrong item")
	}
	deleted, err := s.DeletePhoto(ctx, it.ID, p2.ID)
	if err != nil || deleted.Path != "2.jpg" {
		t.Fatalf("delete cover: %+v %v", deleted, err)
	}
	photos, _ = s.Photos(ctx, it.ID)
	if len(photos) != 1 || !photos[0].IsCover {
		t.Errorf("cover not promoted: %+v", photos)
	}
	if _, err := s.DeletePhoto(ctx, it.ID, p2.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
}

func TestCategoriesAndHelpers(t *testing.T) {
	s, _, _ := newService(t)
	cats, err := s.Categories(context.Background())
	if err != nil || len(cats) < 30 || cats[0].ParentID != nil || cats[0].Key != "category.tops" {
		t.Errorf("categories = %d %v", len(cats), err)
	}
	leaf := false
	for _, c := range cats {
		if c.ParentID != nil && *c.ParentID == 1 && c.Key == "category.tops.tshirt" {
			leaf = true
		}
	}
	if !leaf {
		t.Error("leaf category missing")
	}
	got := NormalizeTags(" Basic, basic ,, SUMMER,  " + string(make([]byte, 41)))
	if len(got) != 2 || got[0] != "basic" || got[1] != "summer" {
		t.Errorf("NormalizeTags = %v", got)
	}
	if ftsQuery(`he said "hi" there`) != `"he"* "said"* """hi"""* "there"*` {
		t.Errorf("ftsQuery = %q", ftsQuery(`he said "hi" there`))
	}
}

func TestClosedDB(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	it := sample("x")
	_ = s.Create(ctx, it)
	_ = conn.Close()
	if err := s.Create(ctx, sample("y")); err == nil {
		t.Error("Create")
	}
	if _, _, err := s.List(ctx, Filter{}); err == nil {
		t.Error("List")
	}
	if _, err := s.Count(ctx); err == nil {
		t.Error("Count")
	}
	if _, err := s.Tags(ctx); err == nil {
		t.Error("Tags")
	}
	if _, err := s.Categories(ctx); err == nil {
		t.Error("Categories")
	}
	if _, err := s.Locations(ctx); err == nil {
		t.Error("Locations")
	}
	if _, err := s.CreateLocation(ctx, "x", "box"); err == nil {
		t.Error("CreateLocation")
	}
	if err := s.DeleteLocation(ctx, 1); err == nil {
		t.Error("DeleteLocation")
	}
	if _, err := s.Photos(ctx, it.ID); err == nil {
		t.Error("Photos")
	}
	if err := s.SetCover(ctx, it.ID, 1); err == nil {
		t.Error("SetCover")
	}
	if err := s.Delete(ctx, it.ID); err == nil {
		t.Error("Delete")
	}
}

func TestBadTimestamps(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	it := sample("x")
	_ = s.Create(ctx, it)
	_ = s.AddPhoto(ctx, &Photo{ItemID: it.ID, Path: "a", ThumbPath: "b"})
	_, _ = s.CreateLocation(ctx, "L", "box")
	for _, col := range []string{"created_at", "updated_at", "purchased_at", "deleted_at"} {
		conn.Exec(`UPDATE items SET ` + col + ` = 'bad'`)
		if _, err := s.Get(ctx, it.ID); err == nil && col != "deleted_at" {
			t.Errorf("item bad %s accepted", col)
		}
		if _, _, err := s.List(ctx, Filter{}); err == nil && col != "deleted_at" {
			t.Errorf("list bad %s accepted", col)
		}
		conn.Exec(`UPDATE items SET `+col+` = ?`, map[bool]any{true: ts(t0), false: nil}[col == "created_at" || col == "updated_at"])
	}
	conn.Exec(`UPDATE item_photos SET created_at = 'bad'`)
	if _, err := s.Photos(ctx, it.ID); err == nil {
		t.Error("photo bad ts")
	}
	conn.Exec(`UPDATE locations SET created_at = 'bad'`)
	if _, err := s.Locations(ctx); err == nil {
		t.Error("location bad ts")
	}
}
