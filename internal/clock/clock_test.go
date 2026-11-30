package clock

import (
	"testing"
	"time"
)

func TestReal(t *testing.T) {
	now := Real{}.Now()
	if time.Since(now) > time.Second || now.Location() != time.UTC {
		t.Errorf("Real.Now() = %v", now)
	}
}

func TestFake(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	f := NewFake(start)
	if !f.Now().Equal(start) || f.Now().Location() != time.UTC {
		t.Errorf("Now = %v", f.Now())
	}
	f.Advance(time.Hour)
	if !f.Now().Equal(start.Add(time.Hour)) {
		t.Errorf("after Advance = %v", f.Now())
	}
	f.Set(start)
	if !f.Now().Equal(start) {
		t.Errorf("after Set = %v", f.Now())
	}
}
