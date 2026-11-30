package http

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestInsightsAndInsurance(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/insights")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		tee := e.createItem(map[string]string{"name": "Tee", "price": "20", "brand": "Uniqlo", "colors": "black", "purchased_at": "2026-02-10"}, filePart{"photos", "a.png", pngFile(t, 20, 20)})
		e.createItem(map[string]string{"name": "Coat", "price": "200", "brand": "Zara", "owner": "shared", "category_id": "23"})
		e.expect(e.post(tee+"/wear"), http.StatusSeeOther, tee)
		e.expect(e.post(tee+"/repairs", "description", "zip", "cost", "5"), http.StatusSeeOther, tee+"#repairs")

		r = e.get("/insights?months=6")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		for _, want := range []string{"<strong>2</strong>", "Uniqlo", "Zara", "<meter", `<option value="6" selected>`, `href="/items?color=black"`} {
			if !strings.Contains(r.body, want) {
				t.Errorf("insights missing %q", want)
			}
		}
		if e.lang == "en" && (!strings.Contains(r.body, "EUR\u00a0220.00") || !strings.Contains(r.body, "EUR\u00a05.00") || !strings.Contains(r.body, "Feb")) {
			t.Errorf("insights numbers:\n%s", r.body)
		}
		e.expect(e.get("/insights?months=7"), http.StatusOK, "")

		r = e.get("/insights/insurance")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Coat") || !strings.Contains(r.body, "Tee") || !strings.Contains(r.body, `class="thumb-m"`) || !strings.Contains(r.body, "data-print") {
			t.Errorf("insurance page:\n%s", r.body)
		}
		if e.lang == "en" && !strings.Contains(r.body, "EUR\u00a0220.00") {
			t.Error("insurance total")
		}
		first := regexp.MustCompile(`<strong>(Coat|Tee)</strong>`).FindStringSubmatch(r.body)
		if first == nil || first[1] != "Coat" {
			t.Error("most valuable first")
		}
	})
}

func TestActivityFeed(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/activity")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		loc := e.createItem(map[string]string{"name": "Tee"})
		e.expect(e.post(loc+"/wear"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/lend", "borrower", "Cy"), http.StatusSeeOther, loc+"#loans")
		e.expect(e.post(loc+"/return"), http.StatusSeeOther, loc+"#loans")
		e.expect(e.post(loc+"/delete"), http.StatusSeeOther, "/items")
		id := strings.TrimPrefix(loc, "/items/")
		e.expect(e.post("/trash/"+id+"/restore"), http.StatusSeeOther, loc)
		r = e.get("/activity")
		e.noLeaks(r.body)
		if strings.Count(r.body, `href="`+loc+`"`) != 6 || !strings.Contains(r.body, "Ana") || !strings.Contains(r.body, "Tee → Cy") {
			t.Errorf("activity feed:\n%s", r.body)
		}
		if e.lang == "en" {
			for _, want := range []string{"added", "wore", "lent", "got back", "deleted", "restored"} {
				if !strings.Contains(r.body, want) {
					t.Errorf("activity missing %q", want)
				}
			}
		}
	})
}

func TestBulkEditAndFilters(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		e.expect(e.post("/locations", "name", "Box", "kind", "box"), http.StatusSeeOther, "/locations")
		a := e.createItem(map[string]string{"name": "A tee"})
		b := e.createItem(map[string]string{"name": "B tee"})
		idA, idB := strings.TrimPrefix(a, "/items/"), strings.TrimPrefix(b, "/items/")

		r := e.get("/items?view=table")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `action="/items/bulk-edit"`) || !strings.Contains(r.body, `formaction="/labels"`) {
			t.Error("bulk bar")
		}
		e.expect(e.post("/items/bulk-edit", "ids", idA, "ids", idB, "status", "storage", "location_id", "1", "owner", "shared", "category_id", "17", "tags", "winter, bulk", "return", "/items?view=table"), http.StatusSeeOther, "/items?view=table")
		r = e.get(a)
		e.noLeaks(r.body)
		for _, want := range []string{"Box", ">bulk<", ">winter<"} {
			if !strings.Contains(r.body, want) {
				t.Errorf("bulk edit missing %q:\n%s", want, r.body)
			}
		}
		if e.lang == "en" && (!strings.Contains(r.body, "In storage") || !strings.Contains(r.body, "Jeans") || !strings.Contains(r.body, "Shared")) {
			t.Error("bulk edit fields")
		}
		e.expect(e.post("/items/bulk-edit", "ids", idA, "status", "nope"), http.StatusNotFound, "")
		e.expect(e.post("/items/bulk-edit", "ids", idA, "location_id", "none", "owner", "1"), http.StatusSeeOther, "/items?view=table")
		if strings.Contains(e.get(a).body, "Box") {
			t.Error("location not cleared")
		}
		e.expect(e.post("/items/bulk-edit", "status", "active"), http.StatusSeeOther, "/items?view=table")

		r = e.get("/items?status=storage&view=table")
		if !strings.Contains(r.body, `name="query" value="status=storage&amp;view=table"`) {
			t.Errorf("save filter form missing:\n%s", r.body)
		}
		e.expect(e.post("/filters", "name", "", "query", "status=storage"), http.StatusSeeOther, "/items?status=storage")
		e.expect(e.post("/filters", "name", "In storage", "query", "?status=storage&view=table&page=3"), http.StatusSeeOther, "/items?status=storage&view=table")
		r = e.get("/items")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `href="/items?status=storage&amp;view=table"`) || !strings.Contains(r.body, "In storage</a>") {
			t.Errorf("saved filter chip:\n%s", r.body)
		}
		fid := regexp.MustCompile(`/filters/(\d+)/delete`).FindStringSubmatch(r.body)
		if fid == nil {
			t.Fatal("filter id")
		}
		other := e.newClient()
		r = e.post("/admin/invites", "name", "Bo", "role", "member")
		token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
		other.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw)
		if strings.Contains(other.get("/items").body, "In storage</a>") {
			t.Error("filters should be per user")
		}
		e.expect(other.post("/filters/"+fid[1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post("/filters/"+fid[1]+"/delete"), http.StatusSeeOther, "/items")
		e.expect(e.post("/filters/"+fid[1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post("/filters/x/delete"), http.StatusNotFound, "")
		e.expect(e.post("/filters", "name", "x", "query", "%zz"), http.StatusSeeOther, "/items?")
		_ = idB
	})
}

func TestLabels(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/labels")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		e.expect(e.post("/locations", "name", "Attic box", "kind", "box"), http.StatusSeeOther, "/locations")
		a := e.createItem(map[string]string{"name": "Tee", "brand": "Uniqlo"})
		r = e.get("/labels?kind=locations")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Attic box") || strings.Count(r.body, "data:image/png;base64,") != 1 {
			t.Errorf("location labels:\n%s", r.body)
		}
		r = e.get("/labels?kind=items&ids=" + strings.TrimPrefix(a, "/items/") + "&ids=999&ids=x")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Tee") || !strings.Contains(r.body, "Uniqlo") || strings.Count(r.body, "data:image/png;base64,") != 1 {
			t.Errorf("item labels:\n%s", r.body)
		}
	})
}

func TestSettings(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/admin/settings")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `value="Home"`) || !strings.Contains(r.body, `value="Europe/Dublin"`) {
			t.Error("settings prefill")
		}
		r = e.post("/admin/settings", "household_name", "", "currency", "eur", "size_system", "XX", "timezone", "Mars", "locale", "zz")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `<span class="error">`) != 5 {
			t.Errorf("expected 5 errors:\n%s", r.body)
		}
		e.expect(e.post("/admin/settings", "household_name", "Casa", "currency", "GBP", "size_system", "UK", "timezone", "Europe/London", "locale", "en"), http.StatusSeeOther, "/admin/settings")
		r = e.get("/admin/settings")
		if !strings.Contains(r.body, `value="Casa"`) || !strings.Contains(r.body, `value="GBP"`) {
			t.Error("settings not saved")
		}
		loc := e.createItem(map[string]string{"name": "Tee", "price": "10"})
		if !strings.Contains(e.get(loc).body, "GBP") {
			t.Error("currency not refreshed")
		}
		if !strings.Contains(e.get("/activity").body, "Casa") {
			t.Error("settings change not recorded")
		}
		member := e.newClient()
		r = e.post("/admin/invites", "name", "Bo", "role", "member")
		token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
		member.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw)
		e.expect(member.get("/admin/settings"), http.StatusForbidden, "")
	})
}

func TestPhase6_serverErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	_ = e.conn.Close()
	for _, p := range []string{"/insights", "/insights/insurance", "/activity", "/labels", "/items"} {
		e.expect(e.get(p), http.StatusInternalServerError, "")
	}
}
