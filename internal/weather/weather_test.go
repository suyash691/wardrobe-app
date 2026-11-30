package weather

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

func TestToday(t *testing.T) {
	var hits int32
	body := `{"daily":{"time":["2026-03-01"],"temperature_2m_max":[8.5],"temperature_2m_min":[2.1],"precipitation_sum":[3.2]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Query().Get("latitude") != "53.3500" || r.URL.Query().Get("timezone") != "Europe/Dublin" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		switch r.URL.Query().Get("longitude") {
		case "-9.0000":
			w.WriteHeader(500)
		case "-8.0000":
			w.Write([]byte(`{"daily":{}}`))
		case "-7.0000":
			w.Write([]byte(`not json`))
		case "-5.0000":
			w.Write([]byte(`{"daily":{"time":["bad"],"temperature_2m_max":[1],"temperature_2m_min":[0]}}`))
		default:
			w.Write([]byte(body))
		}
	}))
	defer srv.Close()
	clk := clock.NewFake(time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC))
	c := New(clk)
	c.BaseURL = srv.URL
	ctx := context.Background()

	f, err := c.Today(ctx, 53.35, -6.26, "Europe/Dublin")
	if err != nil || f.MaxC != 8.5 || f.MinC != 2.1 || f.Season != "winter" || !f.Rainy() || f.Date.Day() != 1 {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := c.Today(ctx, 53.35, -6.26, "Europe/Dublin"); err != nil || atomic.LoadInt32(&hits) != 1 {
		t.Error("cache miss")
	}
	clk.Advance(4 * time.Hour)
	if _, err := c.Today(ctx, 53.35, -6.26, "Europe/Dublin"); err != nil || atomic.LoadInt32(&hits) != 2 {
		t.Error("cache should expire")
	}
	for _, lon := range []float64{-9, -8, -7, -5} {
		if _, err := c.Today(ctx, 53.35, lon, "Europe/Dublin"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("lon %v: %v", lon, err)
		}
	}
	c.BaseURL = "http://127.0.0.1:1"
	if _, err := c.Today(ctx, 53.35, -4, "Europe/Dublin"); !errors.Is(err, ErrUnavailable) {
		t.Error("connection refused")
	}
	c.BaseURL = "::bad"
	if _, err := c.Today(ctx, 1, 1, "UTC"); err == nil {
		t.Error("bad url")
	}
}

func TestSeasonFor(t *testing.T) {
	for temp, want := range map[float64]string{-3: "winter", 9.9: "winter", 10: "autumn", 16.9: "autumn", 17: "spring", 22.9: "spring", 23: "summer", 35: "summer"} {
		if got := SeasonFor(temp); got != want {
			t.Errorf("%v -> %s want %s", temp, got, want)
		}
	}
	if (Forecast{RainMM: 0.5}).Rainy() {
		t.Error("drizzle")
	}
}
