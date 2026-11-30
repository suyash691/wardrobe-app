package http

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/susaluj/wardrobe/internal/i18n"
)

func pngFile(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x * 3), uint8(y * 3), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func noisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(1))
	for i := range img.Pix {
		img.Pix[i] = byte(rng.Intn(256))
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type filePart struct {
	field, name string
	data        []byte
}

func (e *env) postMultipart(path string, fields map[string]string, files ...filePart) resp {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField(csrfField, e.csrf())
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	for _, f := range files {
		part, err := mw.CreateFormFile(f.field, f.name)
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = part.Write(f.data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return e.do(req)
}

var itemURL = regexp.MustCompile(`^/items/(\d+)$`)

func (e *env) createItem(fields map[string]string, files ...filePart) string {
	e.t.Helper()
	base := map[string]string{"name": "Black tee", "category_id": "11", "owner": "1", "status": "active", "condition": "good", "quantity": "1"}
	for k, v := range fields {
		base[k] = v
	}
	r := e.postMultipart("/items", base, files...)
	if r.code != http.StatusSeeOther || !itemURL.MatchString(r.location) {
		e.t.Fatalf("create item: %d %s\n%s", r.code, r.location, r.body)
	}
	return r.location
}

func TestItems_crud(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/items")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `href="/items/new"`) {
			t.Error("add link missing")
		}
		r = e.get("/items/new")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `capture="environment"`) || !strings.Contains(r.body, `enctype="multipart/form-data"`) {
			t.Error("camera upload input missing")
		}

		r = e.postMultipart("/items", map[string]string{"name": "", "category_id": "", "quantity": "0", "price": "abc", "purchased_at": "yesterday"})
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		if strings.Count(r.body, `class="error"`) != 5 {
			t.Errorf("expected 5 errors:\n%s", r.body)
		}

		loc := e.createItem(map[string]string{
			"name": " Black tee ", "brand": "Uniqlo", "size": "M", "colors": "black", "seasons": "all", "price": "19,99",
			"purchased_at": "2025-06-01", "store": "Uniqlo Dublin", "tags": "Basic, summer", "notes": "soft",
		}, filePart{"photos", "a.png", pngFile(t, 800, 600)}, filePart{"photos", "b.png", pngFile(t, 300, 300)})
		r = e.get(loc)
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		for _, want := range []string{"Black tee", "Uniqlo", "Uniqlo Dublin", "soft", "basic", "summer", "?size=thumb", "/photos/"} {
			if !strings.Contains(r.body, want) {
				t.Errorf("detail missing %q", want)
			}
		}
		if e.lang == "en" {
			for _, want := range []string{"EUR\u00a019.99", "1 Jun 2025", "T-shirt", "Tops", "Ana", "Black", "All year"} {
				if !strings.Contains(r.body, want) {
					t.Errorf("detail missing %q", want)
				}
			}
		}
		if strings.Count(r.body, "?size=thumb") != 2 {
			t.Errorf("expected 2 photos:\n%s", r.body)
		}
		if !strings.Contains(r.body, `class="flash"`) {
			t.Error("created flash missing")
		}

		photos := regexp.MustCompile(`/photos/(\d+)\?size=thumb`).FindAllStringSubmatch(r.body, -1)
		img := e.get("/photos/" + photos[0][1] + "?size=thumb")
		e.expect(img, http.StatusOK, "")
		if img.header.Get("Content-Type") != "image/jpeg" || !strings.Contains(img.header.Get("Cache-Control"), "private") {
			t.Errorf("photo headers %v", img.header)
		}
		cfg, _, err := image.DecodeConfig(strings.NewReader(img.body))
		if err != nil || cfg.Width != 400 || cfg.Height != 400 {
			t.Errorf("thumb %v %v", cfg, err)
		}
		full := e.get("/photos/" + photos[0][1])
		cfg, _, _ = image.DecodeConfig(strings.NewReader(full.body))
		if cfg.Width != 800 || cfg.Height != 600 {
			t.Errorf("full %v", cfg)
		}
		e.expect(e.get("/photos/999"), http.StatusNotFound, "")
		e.expect(e.get("/photos/x"), http.StatusNotFound, "")
		e.expect(e.newClient().get("/photos/"+photos[0][1]), http.StatusSeeOther, "/login?next=/photos/"+photos[0][1])

		e.expect(e.post(loc+"/photos/"+photos[1][1]+"/cover"), http.StatusSeeOther, loc)
		r = e.get(loc)
		if !strings.Contains(r.body, "/photos/"+photos[1][1]+"?size=thumb") {
			t.Error("cover photo not first")
		}
		e.expect(e.post(loc+"/photos/999/cover"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/photos/x/cover"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/photos/"+photos[1][1]+"/delete"), http.StatusSeeOther, loc)
		e.expect(e.get("/photos/"+photos[1][1]), http.StatusNotFound, "")
		e.expect(e.post(loc+"/photos/"+photos[1][1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/photos/x/delete"), http.StatusNotFound, "")

		r = e.postMultipart(loc+"/photos", nil, filePart{"photos", "c.png", pngFile(t, 20, 20)})
		e.expect(r, http.StatusSeeOther, loc)
		if strings.Count(e.get(loc).body, "?size=thumb") != 2 {
			t.Error("photo upload did not add")
		}
		r = e.postMultipart(loc+"/photos", nil, filePart{"photos", "x.txt", []byte("not an image")})
		e.expect(r, http.StatusSeeOther, loc)
		if e.lang == "en" && !strings.Contains(e.get(loc).body, "not a photo") {
			t.Error("invalid photo flash missing")
		}
		r = e.postMultipart(loc+"/photos", nil, filePart{"photos", "big.png", noisyPNG(t, 600, 600)})
		e.expect(r, http.StatusSeeOther, loc)
		if e.lang == "en" && !strings.Contains(e.get(loc).body, "over the size limit") {
			t.Error("too large flash missing")
		}

		r = e.get(loc + "/edit")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		for _, want := range []string{`value="Black tee"`, `value="19.99"`, `value="2025-06-01"`, `value="basic, summer"`, `value="black" checked`, `value="all" checked`} {
			if !strings.Contains(r.body, want) {
				t.Errorf("edit form missing %s", want)
			}
		}
		r = e.postMultipart(loc, map[string]string{"name": "Black t-shirt", "category_id": "11", "owner": "shared", "status": "laundry", "condition": "worn", "quantity": "2", "price": "", "tags": ""})
		e.expect(r, http.StatusSeeOther, loc)
		r = e.get(loc)
		if !strings.Contains(r.body, "Black t-shirt") || !strings.Contains(r.body, "×2") || strings.Contains(r.body, "basic") {
			t.Errorf("update not applied:\n%s", r.body)
		}
		r = e.postMultipart(loc, map[string]string{"name": "", "category_id": "11"})
		e.expect(r, http.StatusUnprocessableEntity, "")

		r = e.post(loc + "/duplicate")
		e.expect(r, http.StatusSeeOther, "")
		if !strings.HasSuffix(r.location, "/edit") || r.location == loc+"/edit" {
			t.Errorf("duplicate redirect %s", r.location)
		}
		dupLoc := strings.TrimSuffix(r.location, "/edit")
		r = e.get(dupLoc)
		if !strings.Contains(r.body, "Black t-shirt") || strings.Contains(r.body, "?size=thumb") {
			t.Error("duplicate should copy fields but not photos")
		}

		e.expect(e.post(dupLoc+"/delete"), http.StatusSeeOther, "/items")
		e.expect(e.get(dupLoc), http.StatusNotFound, "")
		e.expect(e.post(dupLoc+"/delete"), http.StatusNotFound, "")
		e.expect(e.get("/items/999"), http.StatusNotFound, "")
		e.expect(e.get("/items/x"), http.StatusNotFound, "")
		e.expect(e.get("/items/x/edit"), http.StatusNotFound, "")
	})
}

func TestItems_listFiltersAndViews(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		e.expect(e.post("/locations", "name", "Wardrobe", "kind", "wardrobe"), http.StatusSeeOther, "/locations")
		e.createItem(map[string]string{"name": "Black tee", "category_id": "11", "colors": "black", "tags": "basic", "location_id": "1", "price": "15"})
		e.createItem(map[string]string{"name": "Blue jeans", "category_id": "17", "colors": "blue", "status": "laundry", "price": "90"})
		e.createItem(map[string]string{"name": "Shared umbrella", "category_id": "6", "owner": "shared", "seasons": "winter"})

		cases := map[string][]string{
			"":                                  {"Black tee", "Blue jeans", "Shared umbrella"},
			"?q=blue":                           {"Blue jeans"},
			"?owner=shared":                     {"Shared umbrella"},
			"?owner=1":                          {"Black tee", "Blue jeans"},
			"?category=1":                       {"Black tee"},
			"?color=blue":                       {"Blue jeans"},
			"?season=winter":                    {"Shared umbrella"},
			"?location=1":                       {"Black tee"},
			"?status=laundry":                   {"Blue jeans"},
			"?tag=basic":                        {"Black tee"},
			"?sort=price_desc&view=table":       {"Blue jeans", "Black tee", "Shared umbrella"},
			"?q=zzz":                            {},
			"?owner=1&status=active&view=table": {"Black tee"},
		}
		for query, want := range cases {
			r := e.get("/items" + query)
			e.expect(r, http.StatusOK, "")
			e.noLeaks(r.body)
			got := regexp.MustCompile(`<a href="/items/\d+">([^<]+)</a>`).FindAllStringSubmatch(r.body, -1)
			var names []string
			for _, m := range got {
				names = append(names, m[1])
			}
			if strings.Contains(query, "view=table") {
				if len(names) != len(want) {
					t.Errorf("%s: got %v want %v", query, names, want)
					continue
				}
				for i := range want {
					if names[i] != want[i] {
						t.Errorf("%s: got %v want %v", query, names, want)
						break
					}
				}
			} else {
				for _, w := range want {
					if !strings.Contains(r.body, "<strong>"+w+"</strong>") {
						t.Errorf("%s: missing %q", query, w)
					}
				}
				if len(want) == 0 && !strings.Contains(r.body, `class="muted"`) {
					t.Errorf("%s: empty state missing", query)
				}
			}
		}
		r := e.get("/items?color=blue&view=table")
		if !strings.Contains(r.body, `<option value="blue" selected>`) || !strings.Contains(r.body, `href="/items?color=blue&amp;view=grid"`) {
			t.Errorf("filter state not preserved:\n%s", r.body)
		}
		r = e.get("/")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "<strong>3</strong>") {
			t.Error("home count")
		}
	})
}

func TestItems_pagination(t *testing.T) {
	e := newEnv(t)
	e.setup()
	for i := 0; i < pageSize+1; i++ {
		e.createItem(map[string]string{"name": "Tee " + string(rune('A'+i%26)) + string(rune('a'+i/26))})
	}
	r := e.get("/items?sort=name")
	if !strings.Contains(r.body, `href="/items?page=2&amp;sort=name"`) || strings.Count(r.body, "<strong>Tee") != pageSize {
		t.Errorf("page 1:\n%s", r.body[len(r.body)-800:])
	}
	r = e.get("/items?sort=name&page=2")
	if strings.Count(r.body, "<strong>Tee") != 1 || !strings.Contains(r.body, `href="/items?page=1&amp;sort=name"`) {
		t.Error("page 2")
	}
	e.expect(e.get("/items?page=-3"), http.StatusOK, "")
}

func TestLocations(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/locations")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post("/locations", "name", "", "kind", "attic")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		e.expect(e.post("/locations", "name", "Top drawer", "kind", "drawer"), http.StatusSeeOther, "/locations")
		r = e.get("/locations")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `value="Top drawer"`) {
			t.Error("location not listed")
		}
		e.expect(e.post("/locations/1", "name", "Sock drawer", "kind", "drawer"), http.StatusSeeOther, "/locations")
		e.expect(e.post("/locations/1", "name", "", "kind", "drawer"), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/locations/999", "name", "x", "kind", "drawer"), http.StatusNotFound, "")
		e.expect(e.post("/locations/x", "name", "x", "kind", "drawer"), http.StatusNotFound, "")

		e.createItem(map[string]string{"location_id": "1"})
		e.expect(e.post("/locations/1/delete"), http.StatusSeeOther, "/locations")
		r = e.get("/locations")
		if !strings.Contains(r.body, `value="Sock drawer"`) || !strings.Contains(r.body, `class="flash"`) {
			t.Error("in-use location deleted or no flash")
		}
		e.expect(e.post("/locations/999/delete"), http.StatusSeeOther, "/locations")
		e.expect(e.post("/locations/x/delete"), http.StatusNotFound, "")
	})
}

func TestItems_uploadTooLargeBody(t *testing.T) {
	e := newEnv(t)
	e.setup()
	big := bytes.Repeat([]byte{0}, int(maxPhotosPerRequest*e.srv.deps.Images.MaxBytes+maxFormBytes+1))
	r := e.postMultipart("/items", map[string]string{"name": "x", "category_id": "11"}, filePart{"photos", "big.bin", big})
	e.expect(r, http.StatusBadRequest, "")
	e.noLeaks(r.body)
}

func TestItems_serverErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	loc := e.createItem(nil)
	_ = e.conn.Close()
	for _, p := range []string{"/items", "/items/new", loc, loc + "/edit", "/locations", "/photos/1"} {
		e.expect(e.get(p), http.StatusInternalServerError, "")
	}
}

func TestParseHelpers(t *testing.T) {
	for in, want := range map[string]int64{"19.99": 1999, "19,99": 1999, " 5 ": 500, "0": 0, "0.005": 1} {
		if got, ok := parseMoney(in); !ok || got != want {
			t.Errorf("parseMoney(%q) = %d %v", in, got, ok)
		}
	}
	for _, in := range []string{"abc", "-1", "1e12", ""} {
		if _, ok := parseMoney(in); ok {
			t.Errorf("parseMoney(%q) accepted", in)
		}
	}
	f, page, unworn := parseFilter(map[string][]string{"owner": {"abc"}, "category": {"-1"}, "color": {"teal"}, "page": {"x"}, "unworn": {"999"}}, t0)
	if f.OwnerID != nil || f.CategoryID != nil || f.Color != "" || page != 1 || f.Limit != pageSize || unworn != 0 || f.UnwornSince != nil {
		t.Errorf("parseFilter garbage = %+v %d %d", f, page, unworn)
	}
	f, _, unworn = parseFilter(map[string][]string{"unworn": {"6"}}, t0)
	if unworn != 6 || f.UnwornSince == nil || !f.UnwornSince.Equal(t0.AddDate(0, -6, 0)) {
		t.Errorf("unworn = %d %v", unworn, f.UnwornSince)
	}
	l := lookups{userName: map[int64]string{1: "Ana"}, catLabel: map[int64]string{1: "Tops", 11: "T-shirt"}, catParent: map[int64]string{11: "Tops"}}
	if l.Owner(nil, "Shared") != "Shared" || l.CategoryFull(1) != "Tops" || l.CategoryFull(11) != "Tops › T-shirt" || l.Location(nil) != "" {
		t.Error("lookups")
	}
	_ = i18n.SourceLocale
}
