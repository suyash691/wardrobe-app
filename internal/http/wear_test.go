package http

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestWear(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		loc := e.createItem(map[string]string{"name": "Black tee", "price": "30"})

		r := e.get(loc)
		if e.lang == "en" && !strings.Contains(r.body, "worn 0 times") {
			t.Errorf("initial wear line:\n%s", r.body)
		}
		if !strings.Contains(r.body, `max="2026-03-01"`) {
			t.Error("date input not capped at today")
		}

		e.expect(e.post(loc+"/wear"), http.StatusSeeOther, loc)
		r = e.get(loc)
		e.noLeaks(r.body)
		if e.lang == "en" && (!strings.Contains(r.body, "worn 1 time") || !strings.Contains(r.body, "last worn 1 Mar 2026") || !strings.Contains(r.body, "EUR\u00a030.00 per wear")) {
			t.Errorf("after wear:\n%s", r.body)
		}
		if !strings.Contains(r.body, `class="flash"`) {
			t.Error("worn flash missing")
		}

		e.expect(e.post(loc+"/wear"), http.StatusSeeOther, loc)
		r = e.get(loc)
		if e.lang == "en" && !strings.Contains(r.body, "Already logged") {
			t.Error("duplicate flash missing")
		}

		e.expect(e.post(loc+"/wear", "date", "2026-02-20"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/wear", "date", "2026-02-10"), http.StatusSeeOther, loc)
		r = e.get(loc)
		if e.lang == "en" && !strings.Contains(r.body, "worn 3 times") || !strings.Contains(r.body, "EUR\u00a010.00") && e.lang == "en" {
			t.Errorf("cost per wear not updated:\n%s", r.body)
		}

		e.expect(e.post(loc+"/wear", "date", "2026-03-02"), http.StatusSeeOther, loc)
		if e.lang == "en" && !strings.Contains(e.get(loc).body, "in the future") {
			t.Error("future flash missing")
		}
		e.expect(e.post(loc+"/wear", "date", "soon"), http.StatusSeeOther, loc)
		if e.lang == "en" && !strings.Contains(e.get(loc).body, "could not be read") {
			t.Error("bad date flash missing")
		}

		r = e.get(loc)
		ids := regexp.MustCompile(`/wear/(\d+)/delete`).FindAllStringSubmatch(r.body, -1)
		if len(ids) != 3 {
			t.Fatalf("expected 3 wear rows, got %d", len(ids))
		}
		e.expect(e.post(loc+"/wear/"+ids[0][1]+"/delete"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/wear/"+ids[0][1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/wear/x/delete"), http.StatusNotFound, "")
		r = e.get(loc)
		if e.lang == "en" && !strings.Contains(r.body, "worn 2 times") {
			t.Error("wear not removed")
		}
		e.expect(e.post("/items/999/wear"), http.StatusNotFound, "")
		e.expect(e.post("/items/999/wear/1/delete"), http.StatusNotFound, "")
	})
}

func TestWear_householdDay(t *testing.T) {
	e := newEnv(t)
	e.post("/setup", "household_name", "Home", "currency", "EUR", "size_system", "EU", "timezone", "Pacific/Auckland", "locale", "en",
		"admin_name", "Ana", "email", "ana@example.com", "password", pw, "password_confirm", pw)
	e.clk.Set(time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC))
	loc := e.createItem(nil)
	e.expect(e.post(loc+"/wear"), http.StatusSeeOther, loc)
	if !strings.Contains(e.get(loc).body, "last worn 2 Mar 2026") {
		t.Error("wear should land on the household's calendar day")
	}
}

func TestBulkStatusAndLaundry(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		a := e.createItem(map[string]string{"name": "A tee"})
		b := e.createItem(map[string]string{"name": "B tee"})
		e.createItem(map[string]string{"name": "C tee"})
		idA, idB := strings.TrimPrefix(a, "/items/"), strings.TrimPrefix(b, "/items/")

		r := e.get("/items?view=table")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `data-check-all="ids"`) || strings.Count(r.body, `name="ids"`) != 3 {
			t.Error("bulk form missing")
		}
		e.expect(e.post("/items/bulk", "ids", idA, "ids", idB, "status", "laundry", "return", "/items?view=table"), http.StatusSeeOther, "/items?view=table")
		e.expect(e.post("/items/bulk", "ids", idA, "status", "nope"), http.StatusNotFound, "")
		e.expect(e.post("/items/bulk", "status", "laundry", "return", "https://evil.example/x"), http.StatusSeeOther, "/items")
		e.expect(e.post("/items/bulk", "status", "laundry", "return", "//evil.example"), http.StatusSeeOther, "/items")

		r = e.get("/laundry")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if strings.Count(r.body, `name="ids"`) != 2 || !strings.Contains(r.body, "A tee") || strings.Contains(r.body, "C tee") {
			t.Errorf("laundry list:\n%s", r.body)
		}
		r = e.get("/")
		if !strings.Contains(r.body, `href="/laundry"><strong>2</strong>`) {
			t.Error("dashboard laundry count")
		}

		r = e.get(a)
		if !strings.Contains(r.body, `name="status" value="active"`) {
			t.Error("item in laundry should offer mark clean")
		}
		e.expect(e.post("/items/bulk", "ids", idA, "status", "active", "return", "/laundry"), http.StatusSeeOther, "/laundry")
		r = e.get("/laundry")
		if strings.Count(r.body, `name="ids"`) != 1 {
			t.Error("mark clean did not remove A")
		}
		e.expect(e.post("/items/bulk", "ids", idB, "status", "active", "return", "/laundry"), http.StatusSeeOther, "/laundry")
		r = e.get("/laundry")
		e.noLeaks(r.body)
		if strings.Contains(r.body, `name="ids"`) {
			t.Error("laundry should be empty")
		}
	})
}

func TestDashboard(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `href="/items/new"`) {
			t.Error("empty dashboard should offer add item")
		}

		worn := e.createItem(map[string]string{"name": "Worn tee", "price": "20"})
		e.createItem(map[string]string{"name": "Shared coat", "owner": "shared", "category_id": "23", "price": "100", "quantity": "2"})
		e.createItem(map[string]string{"name": "Never shirt", "category_id": "12"})
		e.expect(e.post(worn+"/wear"), http.StatusSeeOther, worn)
		e.clk.Advance(24 * time.Hour)

		r = e.get("/")
		e.noLeaks(r.body)
		for _, want := range []string{"<strong>3</strong>", "<strong>EUR\u00a0220.00</strong>", "<meter", "Worn tee", "Never shirt", `href="/items?owner=shared"`, `href="/items?status=active"`, `href="/items?category=4"`} {
			if !strings.Contains(r.body, want) {
				t.Errorf("dashboard missing %q", want)
			}
		}
		if e.lang == "en" && !strings.Contains(r.body, "Not worn in 6 months") {
			t.Error("declutter section missing")
		}

		r = e.get("/items?status=active&unworn=6&sort=oldest")
		e.noLeaks(r.body)
		if strings.Contains(r.body, "<strong>Worn tee</strong>") || !strings.Contains(r.body, "<strong>Never shirt</strong>") || !strings.Contains(r.body, `<option value="6" selected>`) {
			t.Errorf("unworn filter:\n%s", r.body)
		}
		r = e.get("/items?sort=last_worn&view=table")
		first := regexp.MustCompile(`<a href="/items/\d+">([^<]+)</a>`).FindStringSubmatch(r.body)
		if first == nil || first[1] != "Worn tee" {
			t.Errorf("last_worn sort: %v", first)
		}
	})
}

func TestBackTo(t *testing.T) {
	cases := map[string]string{"": "/x", "/items?view=table": "/items?view=table", "https://evil.example/": "/x", "//evil": "/x", "items": "/x", "/a b": "/a%20b"}
	for in, want := range cases {
		r, _ := http.NewRequest(http.MethodPost, "/", nil)
		r.PostForm = map[string][]string{"return": {in}}
		if got := backTo(r, "/x"); got != want {
			t.Errorf("backTo(%q) = %q, want %q", in, got, want)
		}
	}
}
