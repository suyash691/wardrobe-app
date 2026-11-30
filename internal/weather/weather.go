// Package weather fetches today's forecast from Open-Meteo (free, no key)
// for the household's coordinates and maps it onto the app's seasons so
// outfit suggestions can match the day.
package weather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

const DefaultBaseURL = "https://api.open-meteo.com/v1/forecast"

type Forecast struct {
	Date      time.Time
	MinC      float64
	MaxC      float64
	RainMM    float64
	Season    string
	FetchedAt time.Time
}

// Rainy is true when meaningful rain is expected.
func (f Forecast) Rainy() bool { return f.RainMM >= 1 }

type Client struct {
	BaseURL string
	HTTP    *http.Client
	clock   clock.Clock
	TTL     time.Duration

	mu    sync.Mutex
	cache map[string]Forecast
}

func New(clk clock.Clock) *Client {
	return &Client{BaseURL: DefaultBaseURL, HTTP: &http.Client{Timeout: 8 * time.Second}, clock: clk, TTL: 3 * time.Hour, cache: map[string]Forecast{}}
}

var ErrUnavailable = errors.New("weather unavailable")

// Today returns the forecast for the household day, cached for TTL.
func (c *Client) Today(ctx context.Context, lat, lon float64, tz string) (*Forecast, error) {
	key := fmt.Sprintf("%.2f,%.2f,%s", lat, lon, tz)
	now := c.clock.Now()
	c.mu.Lock()
	if f, ok := c.cache[key]; ok && now.Sub(f.FetchedAt) < c.TTL {
		c.mu.Unlock()
		return &f, nil
	}
	c.mu.Unlock()

	u := fmt.Sprintf("%s?latitude=%.4f&longitude=%.4f&daily=temperature_2m_max,temperature_2m_min,precipitation_sum&forecast_days=1&timezone=%s", c.BaseURL, lat, lon, tz)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	var body struct {
		Daily struct {
			Time []string  `json:"time"`
			Max  []float64 `json:"temperature_2m_max"`
			Min  []float64 `json:"temperature_2m_min"`
			Rain []float64 `json:"precipitation_sum"`
		} `json:"daily"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	d := body.Daily
	if len(d.Time) == 0 || len(d.Max) == 0 || len(d.Min) == 0 {
		return nil, fmt.Errorf("%w: empty response", ErrUnavailable)
	}
	date, err := time.Parse("2006-01-02", d.Time[0])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	f := Forecast{Date: date, MinC: d.Min[0], MaxC: d.Max[0], FetchedAt: now}
	if len(d.Rain) > 0 {
		f.RainMM = d.Rain[0]
	}
	f.Season = SeasonFor(f.MaxC)
	c.mu.Lock()
	c.cache[key] = f
	c.mu.Unlock()
	return &f, nil
}

// SeasonFor maps the day's high to the season an item is tagged with.
func SeasonFor(maxC float64) string {
	switch {
	case maxC < 10:
		return "winter"
	case maxC < 17:
		return "autumn"
	case maxC < 23:
		return "spring"
	default:
		return "summer"
	}
}
