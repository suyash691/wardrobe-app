package http

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTripsFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		e.expect(e.post("/locations", "name", "Suitcase", "kind", "suitcase"), http.StatusSeeOther, "/locations")
		e.expect(e.post("/locations", "name", "Wardrobe", "kind", "wardrobe"), http.StatusSeeOther, "/locations")
		tee := e.createItem(map[string]string{"name": "Tee", "location_id": "2"})
		teeID := strings.TrimPrefix(tee, "/items/")

		r := e.get("/trips")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post("/trips", "name", "", "starts_on", "bad", "ends_on", "2026-01-01")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		r = e.post("/trips", "name", "Lisbon", "starts_on", "2026-04-10", "ends_on", "2026-04-01")
		e.expect(r, http.StatusUnprocessableEntity, "")

		r = e.post("/trips", "name", "Lisbon", "starts_on", "2026-04-01", "ends_on", "2026-04-05", "location_id", "1")
		e.expect(r, http.StatusSeeOther, "")
		loc := r.location
		if !regexp.MustCompile(`^/trips/\d+$`).MatchString(loc) {
			t.Fatalf("redirect %s", loc)
		}
		r = e.get(loc)
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `name="item_ids" value="`+teeID+`"`) {
			t.Error("available item missing")
		}
		e.expect(e.post(loc+"/items", "item_ids", teeID, "item_ids", "999"), http.StatusSeeOther, loc)
		r = e.get(loc)
		if !strings.Contains(r.body, `value="packed"`) || strings.Contains(r.body, `name="item_ids"`) {
			t.Errorf("list after add:\n%s", r.body)
		}
		e.expect(e.post(loc+"/items/"+teeID+"/pack", "state", "packed"), http.StatusSeeOther, loc)
		if !strings.Contains(e.get(tee).body, "Suitcase") {
			t.Error("packed item should be in the suitcase")
		}
		r = e.get("/trips")
		if !strings.Contains(r.body, `<meter value="1" max="1">`) {
			t.Error("progress meter")
		}
		e.expect(e.post(loc+"/items/"+teeID+"/pack", "state", "not_packed"), http.StatusSeeOther, loc)
		if !strings.Contains(e.get(tee).body, "Wardrobe") {
			t.Error("unpacking before trip should restore location")
		}
		e.expect(e.post(loc+"/items/"+teeID+"/pack", "state", "packed"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/items/"+teeID+"/pack", "state", "unpacked"), http.StatusSeeOther, loc)
		if !strings.Contains(e.get(loc).body, `value="repack"`) || !strings.Contains(e.get(tee).body, "Wardrobe") {
			t.Error("unpacked state")
		}
		e.expect(e.post(loc+"/items/"+teeID+"/pack", "state", "repack"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/items/999/pack", "state", "packed"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/items/x/pack", "state", "packed"), http.StatusNotFound, "")

		e.expect(e.post(loc, "name", "Lisbon 2", "starts_on", "2026-04-02", "notes", "beach"), http.StatusSeeOther, loc)
		r = e.get(loc)
		if !strings.Contains(r.body, "Lisbon 2") || !strings.Contains(r.body, "beach") {
			t.Error("update")
		}
		e.expect(e.post(loc, "name", "", "starts_on", "x"), http.StatusUnprocessableEntity, "")

		e.expect(e.post(loc+"/items/"+teeID+"/remove"), http.StatusSeeOther, loc)
		e.expect(e.post(loc+"/items/"+teeID+"/remove"), http.StatusNotFound, "")
		e.expect(e.post(loc+"/items/x/remove"), http.StatusNotFound, "")

		e.expect(e.post(loc+"/archive"), http.StatusSeeOther, "/trips")
		r = e.get("/trips")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "<details") {
			t.Error("archived section")
		}
		e.expect(e.post(loc+"/archive", "archived", "0"), http.StatusSeeOther, "/trips")
		e.expect(e.post(loc+"/delete"), http.StatusSeeOther, "/trips")
		e.expect(e.get(loc), http.StatusNotFound, "")
		e.expect(e.get("/trips/x"), http.StatusNotFound, "")
		e.expect(e.post("/trips/999/archive"), http.StatusNotFound, "")
	})
}

func TestRemindersFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		coat := e.createItem(map[string]string{"name": "Coat"})
		e.expect(e.postMultipart(coat+"/purchase", map[string]string{"return_by": "2026-03-03"}), http.StatusSeeOther, coat+"#purchase")

		r := e.get("/reminders")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Coat") || !strings.Contains(r.body, `href="`+coat+`"`) {
			t.Errorf("return reminder missing:\n%s", r.body)
		}

		r = e.post("/reminders", "title", "", "due_on", "bad")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `<span class="error">`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		e.expect(e.post("/reminders", "title", "Winter swap", "due_on", "2026-10-01", "repeat", "yearly", "who", "all"), http.StatusSeeOther, "/reminders")
		e.expect(e.post("/reminders", "title", "Mine", "due_on", "2026-02-01"), http.StatusSeeOther, "/reminders")
		r = e.get("/reminders")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Winter swap") || !strings.Contains(r.body, "Mine") || (e.lang == "en" && !strings.Contains(r.body, "overdue")) {
			t.Errorf("reminders page:\n%s", r.body)
		}
		ids := regexp.MustCompile(`/reminders/(\d+)/(done|delete)`).FindAllStringSubmatch(r.body, -1)
		if len(ids) < 3 {
			t.Fatal("reminder ids")
		}
		var mine string
		for _, m := range ids {
			if m[2] == "delete" {
				mine = m[1]
			}
		}
		e.expect(e.post("/reminders/"+mine+"/done", "return", "/"), http.StatusSeeOther, "/")
		e.expect(e.post("/reminders/"+mine+"/done"), http.StatusNotFound, "")
		e.expect(e.post("/reminders/x/done"), http.StatusNotFound, "")
		e.expect(e.post("/reminders/"+mine+"/delete"), http.StatusSeeOther, "/reminders")
		e.expect(e.post("/reminders/"+mine+"/delete"), http.StatusNotFound, "")
		e.expect(e.post("/reminders/x/delete"), http.StatusNotFound, "")
	})
}

func TestChannelsFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			if strings.HasSuffix(r.URL.Path, "/fail") {
				w.WriteHeader(500)
			}
		}))
		defer srv.Close()

		r := e.get("/account/notifications")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post("/account/notifications", "kind", "bark", "url", "")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/account/notifications", "kind", "bark", "url", "nope")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if !strings.Contains(r.body, `class="error"`) {
			t.Error("url error")
		}
		e.expect(e.post("/account/notifications", "kind", "ntfy", "url", srv.URL+"/ok"), http.StatusSeeOther, "/account/notifications")
		e.expect(e.post("/account/notifications", "kind", "ntfy", "url", srv.URL+"/fail"), http.StatusSeeOther, "/account/notifications")
		r = e.get("/account/notifications")
		e.noLeaks(r.body)
		ids := regexp.MustCompile(`/account/notifications/(\d+)/test`).FindAllStringSubmatch(r.body, -1)
		if len(ids) != 2 {
			t.Fatalf("channels listed = %d", len(ids))
		}
		e.expect(e.post("/account/notifications/"+ids[0][1]+"/test"), http.StatusSeeOther, "/account/notifications")
		if e.lang == "en" && !strings.Contains(e.get("/account/notifications").body, "Test sent") {
			t.Error("test flash")
		}
		e.expect(e.post("/account/notifications/"+ids[1][1]+"/test"), http.StatusSeeOther, "/account/notifications")
		if e.lang == "en" && !strings.Contains(e.get("/account/notifications").body, "could not be delivered") {
			t.Error("test failure flash")
		}
		if hits != 2 {
			t.Errorf("hits = %d", hits)
		}
		e.expect(e.post("/account/notifications/999/test"), http.StatusNotFound, "")
		e.expect(e.post("/account/notifications/x/test"), http.StatusNotFound, "")
		e.expect(e.post("/account/notifications/"+ids[0][1]+"/delete"), http.StatusSeeOther, "/account/notifications")
		e.expect(e.post("/account/notifications/"+ids[0][1]+"/delete"), http.StatusNotFound, "")
		e.expect(e.post("/account/notifications/x/delete"), http.StatusNotFound, "")

		other := e.newClient()
		r = e.post("/admin/invites", "name", "Bo", "role", "member")
		token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
		other.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw)
		e.expect(other.post("/account/notifications/"+ids[1][1]+"/delete"), http.StatusNotFound, "")
	})
}

func TestBackupFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		e.createItem(map[string]string{"name": "Red dress", "price": "49.99", "tags": "party"}, filePart{"photos", "a.png", pngFile(t, 20, 20)})

		r := e.get("/admin/backup")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		r = e.get("/admin/backup/download")
		e.expect(r, http.StatusOK, "")
		if r.header.Get("Content-Type") != "application/zip" || !strings.Contains(r.header.Get("Content-Disposition"), "wardrobe-") {
			t.Errorf("download headers %v", r.header)
		}
		zr, err := zip.NewReader(bytes.NewReader([]byte(r.body)), int64(len(r.body)))
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, f := range zr.File {
			names[f.Name] = true
		}
		if !names["wardrobe.db"] || len(names) < 3 {
			t.Errorf("zip entries %v", names)
		}

		e.expect(e.post("/admin/backup/now"), http.StatusSeeOther, "/admin/backup")
		r = e.get("/admin/backup")
		m := regexp.MustCompile(`/admin/backup/file\?name=(wardrobe-[0-9-]+\.zip)`).FindStringSubmatch(r.body)
		if m == nil {
			t.Fatalf("stored backup not listed:\n%s", r.body)
		}
		e.expect(e.get("/admin/backup/file?name="+m[1]), http.StatusOK, "")
		e.expect(e.get("/admin/backup/file?name=../wardrobe.db"), http.StatusNotFound, "")
		e.expect(e.get("/admin/backup/file?name=nope.zip"), http.StatusNotFound, "")

		r = e.get("/admin/export.csv")
		e.expect(r, http.StatusOK, "")
		if !strings.Contains(r.header.Get("Content-Type"), "text/csv") || !strings.Contains(r.body, "Red dress") || !strings.Contains(r.body, "49.99") {
			t.Errorf("csv export:\n%s", r.body)
		}

		csv := "name,category,owner_email,price,tags\nBlue jeans,category.bottoms.jeans,ana@example.com,90,denim\nBad,,,abc,\n"
		r = e.postMultipart("/admin/import", nil, filePart{"csv", "items.csv", []byte(csv)})
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if e.lang == "en" && !strings.Contains(r.body, "1 item imported") {
			t.Errorf("import result:\n%s", r.body)
		}
		if !strings.Contains(r.body, "line 3") {
			t.Error("row error not reported")
		}
		if !strings.Contains(e.get("/items?q=jeans").body, "Blue jeans") {
			t.Error("imported item missing")
		}
		r = e.postMultipart("/admin/import", nil, filePart{"csv", "x.csv", []byte("brand\nx\n")})
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.postMultipart("/admin/import", nil)
		e.expect(r, http.StatusUnprocessableEntity, "")

		member := e.newClient()
		r = e.post("/admin/invites", "name", "Bo", "role", "member")
		token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
		member.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw)
		e.expect(member.get("/admin/backup"), http.StatusForbidden, "")
		e.expect(member.get("/admin/export.csv"), http.StatusForbidden, "")
	})
}

func TestPhase5_serverErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	r := e.post("/trips", "name", "T")
	loc := r.location
	_ = e.conn.Close()
	for _, p := range []string{"/trips", loc, "/reminders", "/account/notifications", "/admin/backup/download", "/admin/export.csv"} {
		res := e.get(p)
		if res.code != http.StatusInternalServerError && res.code != http.StatusOK {
			t.Errorf("%s: %d", p, res.code)
		}
	}
	_ = time.Now
}
