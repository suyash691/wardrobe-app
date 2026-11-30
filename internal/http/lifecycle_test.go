package http

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTrashFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		loc := e.createItem(map[string]string{"name": "Doomed"}, filePart{"photos", "a.png", pngFile(t, 20, 20)})
		id := strings.TrimPrefix(loc, "/items/")
		r := e.get("/trash")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		e.expect(e.post(loc+"/delete"), http.StatusSeeOther, "/items")
		r = e.get("/trash")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Doomed") || !strings.Contains(r.body, "/trash/"+id+"/restore") {
			t.Errorf("trash listing:\n%s", r.body)
		}
		e.expect(e.post("/trash/"+id+"/restore"), http.StatusSeeOther, loc)
		e.expect(e.get(loc), http.StatusOK, "")
		e.expect(e.post("/trash/"+id+"/restore"), http.StatusNotFound, "")
		e.expect(e.post("/trash/x/restore"), http.StatusNotFound, "")
		e.expect(e.post("/trash/"+id+"/purge"), http.StatusNotFound, "")

		e.expect(e.post(loc+"/delete"), http.StatusSeeOther, "/items")
		e.expect(e.post("/trash/"+id+"/purge"), http.StatusSeeOther, "/trash")
		e.expect(e.get(loc), http.StatusNotFound, "")
		e.expect(e.post("/trash/x/purge"), http.StatusNotFound, "")

		loc2 := e.createItem(map[string]string{"name": "Other"})
		e.expect(e.post(loc2+"/delete"), http.StatusSeeOther, "/items")
		e.expect(e.post("/trash/empty"), http.StatusSeeOther, "/trash")
		r = e.get("/trash")
		if strings.Contains(r.body, "Other") {
			t.Error("trash not emptied")
		}
	})
}

func TestCareRepairs(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		loc := e.createItem(nil)
		e.expect(e.post(loc+"/care", "wash", "hand", "dry", "flat", "iron", "no", "care_notes", "gentle"), http.StatusSeeOther, loc+"#care")
		r := e.get(loc)
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `<option value="hand" selected>`) || !strings.Contains(r.body, `value="gentle"`) {
			t.Error("care not shown")
		}
		e.expect(e.post(loc+"/care", "wash", "boil"), http.StatusNotFound, "")
		e.expect(e.post("/items/999/care"), http.StatusNotFound, "")

		r = e.post(loc+"/repairs", "description", "", "done_on", "bad", "cost", "x")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		if strings.Count(r.body, `class="error"`) != 3 {
			t.Errorf("expected 3 errors:\n%s", r.body)
		}
		e.expect(e.post(loc+"/repairs", "description", "New zip", "cost", "15"), http.StatusSeeOther, loc+"#repairs")
		e.expect(e.post(loc+"/repairs", "description", "Hem", "done_on", "2026-02-01"), http.StatusSeeOther, loc+"#repairs")
		r = e.get(loc)
		if !strings.Contains(r.body, "New zip") || !strings.Contains(r.body, "Hem") || (e.lang == "en" && !strings.Contains(r.body, "EUR\u00a015.00")) {
			t.Errorf("repairs not listed:\n%s", r.body)
		}
		ids := regexp.MustCompile(`/repairs/(\d+)/delete`).FindAllStringSubmatch(r.body, -1)
		if len(ids) != 2 {
			t.Fatal("expected 2 repairs")
		}
		e.expect(e.post(loc+"/repairs/"+ids[0][1]+"/delete"), http.StatusSeeOther, loc+"#repairs")
		e.expect(e.post(loc+"/repairs/"+ids[0][1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/repairs/x/delete"), http.StatusNotFound, "")
	})
}

func TestLoansFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		loc := e.createItem(map[string]string{"name": "Umbrella"})
		r := e.get("/loans")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		r = e.post(loc+"/lend", "borrower", "", "lent_on", "bad", "due_on", "bad")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 3 {
			t.Errorf("expected 3 errors:\n%s", r.body)
		}
		r = e.post(loc+"/lend", "borrower", "Cy", "lent_on", "2026-03-01", "due_on", "2026-02-01")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.expect(e.post(loc+"/return"), http.StatusNotFound, "")

		e.expect(e.post(loc+"/lend", "borrower", "Cy", "due_on", "2026-03-05"), http.StatusSeeOther, loc+"#loans")
		r = e.get(loc)
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Cy") || !strings.Contains(r.body, `action="`+loc+`/return"`) {
			t.Error("open loan not shown")
		}
		e.expect(e.post(loc+"/lend", "borrower", "Di"), http.StatusSeeOther, loc+"#loans")
		if e.lang == "en" && !strings.Contains(e.get(loc).body, "already lent") {
			t.Error("double lend flash")
		}
		r = e.get("/loans")
		if !strings.Contains(r.body, "Umbrella") || strings.Contains(r.body, "overdue") {
			t.Errorf("loans page:\n%s", r.body)
		}
		e.clk.Advance(10 * 24 * time.Hour)
		r = e.get("/loans")
		if e.lang == "en" && !strings.Contains(r.body, "overdue") {
			t.Error("overdue marker missing")
		}
		if !strings.Contains(e.get("/items?status=lent&view=table").body, "Umbrella") {
			t.Error("status not lent")
		}
		e.expect(e.post(loc+"/return", "returned_on", "soon"), http.StatusSeeOther, loc+"#loans")
		e.expect(e.post(loc+"/return", "return", "/loans"), http.StatusSeeOther, "/loans")
		if strings.Contains(e.get("/loans").body, "Umbrella") {
			t.Error("still listed after return")
		}
		if !strings.Contains(e.get("/items?status=active&view=table").body, "Umbrella") {
			t.Error("status not restored")
		}
		e.expect(e.post("/items/999/lend", "borrower", "x"), http.StatusNotFound, "")
	})
}

func TestDisposeAndPurchase(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		loc := e.createItem(map[string]string{"name": "Old boots", "price": "80"})

		r := e.post(loc+"/dispose", "kind", "burned", "done_on", "bad", "amount", "x")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors (bad kind renders no span):\n%s", r.body)
		}
		e.expect(e.post(loc+"/dispose", "kind", "sold", "amount", "25", "recipient", "Vinted"), http.StatusSeeOther, loc)
		r = e.get(loc)
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Vinted") || !strings.Contains(r.body, `action="`+loc+`/dispose/undo"`) || strings.Contains(r.body, `action="`+loc+`/dispose"`) {
			t.Errorf("disposal panel:\n%s", r.body)
		}
		if e.lang == "en" && !strings.Contains(r.body, "EUR\u00a025.00") {
			t.Error("amount missing")
		}
		e.expect(e.post(loc+"/dispose/undo"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/dispose/undo"), http.StatusNotFound, "")
		if !strings.Contains(e.get(loc).body, `action="`+loc+`/dispose"`) {
			t.Error("dispose form should be back")
		}

		r = e.post(loc+"/purchase", "return_by", "bad", "warranty_until", "bad")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		r = e.postMultipart(loc+"/purchase", map[string]string{"return_by": "2026-03-10", "purchase_notes": "gift"}, filePart{"receipt", "r.png", pngFile(t, 30, 30)})
		e.expect(r, http.StatusSeeOther, loc+"#purchase")
		r = e.get(loc)
		if !strings.Contains(r.body, `src="`+loc+`/receipt?size=thumb"`) || !strings.Contains(r.body, `value="2026-03-10"`) || !strings.Contains(r.body, `value="gift"`) {
			t.Errorf("purchase panel:\n%s", r.body)
		}
		img := e.get(loc + "/receipt")
		e.expect(img, http.StatusOK, "")
		if img.header.Get("Content-Type") != "image/jpeg" {
			t.Error("receipt content type")
		}
		e.expect(e.get(loc+"/receipt?size=thumb"), http.StatusOK, "")
		r = e.postMultipart(loc+"/purchase", map[string]string{"return_by": "2026-03-12"}, filePart{"receipt", "r2.png", pngFile(t, 30, 30)})
		e.expect(r, http.StatusSeeOther, loc+"#purchase")
		r = e.postMultipart(loc+"/purchase", nil, filePart{"receipt", "x.txt", []byte("nope")})
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.postMultipart(loc+"/purchase", nil, filePart{"receipt", "big.png", noisyPNG(t, 600, 600)})
		e.expect(r, http.StatusUnprocessableEntity, "")

		loc2 := e.createItem(map[string]string{"name": "No receipt"})
		e.expect(e.get(loc2+"/receipt"), http.StatusNotFound, "")
		e.expect(e.get("/items/999/receipt"), http.StatusNotFound, "")
	})
}

func TestOutfitsFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		tee := e.createItem(map[string]string{"name": "Tee"}, filePart{"photos", "a.png", pngFile(t, 20, 20)})
		jeans := e.createItem(map[string]string{"name": "Jeans"})
		teeID, jeansID := strings.TrimPrefix(tee, "/items/"), strings.TrimPrefix(jeans, "/items/")

		r := e.get("/outfits")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.get("/outfits/new?item=" + teeID)
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `value="`+teeID+`" checked`) {
			t.Error("item preselected")
		}

		r = e.postMultipart("/outfits", map[string]string{"name": ""})
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		r = e.postMultipart("/outfits", map[string]string{"name": "Casual", "item_ids": "999"})
		e.expect(r, http.StatusUnprocessableEntity, "")

		var body = map[string]string{"name": "Casual Friday", "owner": "1", "occasions": "casual", "item_ids": teeID}
		r = e.postMultipart("/outfits", body, filePart{"photo", "o.png", pngFile(t, 40, 40)})
		e.expect(r, http.StatusSeeOther, "")
		oloc := r.location
		if !regexp.MustCompile(`^/outfits/\d+$`).MatchString(oloc) {
			t.Fatalf("redirect %s", oloc)
		}
		r = e.get(oloc)
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Casual Friday") || !strings.Contains(r.body, "Tee") || !strings.Contains(r.body, oloc+"/photo?size=thumb") {
			t.Errorf("outfit page:\n%s", r.body)
		}
		img := e.get(oloc + "/photo?size=thumb")
		e.expect(img, http.StatusOK, "")

		r = e.get(oloc + "/edit")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `value="casual" checked`) || !strings.Contains(r.body, `value="`+teeID+`" checked`) {
			t.Error("edit form prefill")
		}
		req := e.post(oloc, "name", "Casual Friday v2", "owner", "shared", "item_ids", teeID, "item_ids", jeansID, "occasions", "work")
		e.expect(req, http.StatusSeeOther, oloc)
		r = e.get(oloc)
		if !strings.Contains(r.body, "Casual Friday v2") || !strings.Contains(r.body, "Jeans") {
			t.Error("update not applied")
		}
		e.expect(e.post(oloc, "name", "", "item_ids", teeID), http.StatusUnprocessableEntity, "")

		e.expect(e.post(oloc+"/wear"), http.StatusSeeOther, oloc)
		r = e.get(oloc)
		if e.lang == "en" && !strings.Contains(r.body, "worn 1 time") {
			t.Error("outfit wear count")
		}
		if e.lang == "en" && !strings.Contains(e.get(tee).body, "worn 1 time") {
			t.Error("wear not propagated to item")
		}
		e.expect(e.post(oloc+"/wear", "date", "2026-03-02"), http.StatusSeeOther, oloc)
		e.expect(e.post(oloc+"/wear", "date", "bad"), http.StatusSeeOther, oloc)
		e.expect(e.post(oloc+"/wear", "date", "2026-02-01", "return", "/outfits"), http.StatusSeeOther, "/outfits")

		r = e.get("/outfits?occasion=work")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Casual Friday v2") {
			t.Error("occasion filter")
		}
		if strings.Contains(e.get("/outfits?occasion=sport").body, "Casual Friday v2") {
			t.Error("occasion filter should exclude")
		}
		r = e.get(tee)
		if !strings.Contains(r.body, oloc) {
			t.Error("item page should link its outfits")
		}

		r = e.postMultipart(oloc+"/photo", nil, filePart{"photo", "p.png", pngFile(t, 20, 20)})
		e.expect(r, http.StatusSeeOther, oloc)
		r = e.postMultipart(oloc+"/photo", nil, filePart{"photo", "x.txt", []byte("nope")})
		e.expect(r, http.StatusSeeOther, oloc)

		e.expect(e.post(oloc+"/delete"), http.StatusSeeOther, "/outfits")
		e.expect(e.get(oloc), http.StatusNotFound, "")
		e.expect(e.get(oloc+"/photo"), http.StatusNotFound, "")
		e.expect(e.get("/outfits/x"), http.StatusNotFound, "")
		e.expect(e.post("/outfits/999/wear"), http.StatusNotFound, "")
		e.expect(e.get("/outfits/999/edit"), http.StatusNotFound, "")
	})
}

func TestWishlistFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		old := e.createItem(map[string]string{"name": "Old coat"})
		oldID := strings.TrimPrefix(old, "/items/")
		r := e.get("/wishlist")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		r = e.post("/wishlist", "name", "", "url", "nope", "price", "x")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		r = e.post("/wishlist", "name", "Coat", "url", "nope")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.expect(e.post("/wishlist", "name", "Wool coat", "url", "https://shop.example/coat", "price", "199.99", "priority", "1", "replaces", oldID, "notes", "navy"), http.StatusSeeOther, "/wishlist")
		e.expect(e.post("/wishlist", "name", "Socks", "priority", "3"), http.StatusSeeOther, "/wishlist")
		r = e.get("/wishlist")
		e.noLeaks(r.body)
		for _, want := range []string{"Wool coat", "Socks", `href="https://shop.example/coat"`, "Old coat", "navy"} {
			if !strings.Contains(r.body, want) {
				t.Errorf("wishlist missing %q", want)
			}
		}
		if e.lang == "en" && !strings.Contains(r.body, "EUR\u00a0199.99") {
			t.Error("total")
		}
		ids := regexp.MustCompile(`/wishlist/(\d+)/bought`).FindAllStringSubmatch(r.body, -1)
		if len(ids) < 2 {
			t.Fatal("wish ids")
		}
		coatID, socksID := ids[0][1], ids[2][1]

		r = e.get("/wishlist?edit=" + coatID)
		if !strings.Contains(r.body, `value="Wool coat"`) || !strings.Contains(r.body, `value="199.99"`) || !strings.Contains(r.body, `action="/wishlist/`+coatID+`"`) {
			t.Errorf("edit prefill:\n%s", r.body)
		}
		e.expect(e.post("/wishlist/"+coatID, "name", "Wool coat XL", "priority", "2", "price", "150"), http.StatusSeeOther, "/wishlist")
		e.expect(e.post("/wishlist/"+coatID, "name", "x", "url", "bad"), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/wishlist/999", "name", "x"), http.StatusNotFound, "")
		e.expect(e.post("/wishlist/x", "name", "x"), http.StatusNotFound, "")

		r = e.post("/wishlist/"+coatID+"/bought", "add_item", "1")
		e.expect(r, http.StatusSeeOther, "/items/new?name=Wool+coat+XL&price=150.00")
		r = e.get(r.location)
		if !strings.Contains(r.body, `value="Wool coat XL"`) || !strings.Contains(r.body, `value="150.00"`) {
			t.Error("new item not prefilled")
		}
		e.expect(e.post("/wishlist/"+coatID+"/bought"), http.StatusNotFound, "")
		e.expect(e.post("/wishlist/"+socksID+"/bought", "item_id", oldID), http.StatusSeeOther, "/wishlist")
		r = e.get("/wishlist")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "<details") || !strings.Contains(r.body, `href="/items/`+oldID+`"`) {
			t.Error("bought section")
		}
		e.expect(e.get("/wishlist?edit="+coatID), http.StatusOK, "")
		e.expect(e.post("/wishlist/"+coatID+"/delete"), http.StatusSeeOther, "/wishlist")
		e.expect(e.post("/wishlist/"+coatID+"/delete"), http.StatusNotFound, "")
	})
}

func TestLifecycle_serverErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	loc := e.createItem(nil)
	_ = e.conn.Close()
	for _, p := range []string{loc, "/trash", "/loans", "/outfits", "/outfits/new", "/wishlist"} {
		e.expect(e.get(p), http.StatusInternalServerError, "")
	}
}

func TestFormatMoneyInput(t *testing.T) {
	for in, want := range map[int64]string{0: "0.00", 5: "0.05", 1999: "19.99", 15000: "150.00"} {
		if got := formatMoneyInput(in); got != want {
			t.Errorf("%d -> %q want %q", in, got, want)
		}
	}
	if got := splitCSV("a,,b,"); len(got) != 2 {
		t.Errorf("splitCSV = %v", got)
	}
	if moneyOrEmpty(nil) != "" {
		t.Error("moneyOrEmpty")
	}
}
