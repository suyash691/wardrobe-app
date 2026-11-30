package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := map[[2]string]string{
		{"bark", " https://api.day.app/abc/ "}: "https://api.day.app/abc",
		{"ntfy", "https://ntfy.sh/topic"}:      "https://ntfy.sh/topic",
		{"ntfy", "http://192.168.1.5:8080/t"}:  "http://192.168.1.5:8080/t",
	}
	for in, want := range ok {
		if got, err := Validate(in[0], in[1]); err != nil || got != want {
			t.Errorf("%v -> %q %v", in, got, err)
		}
	}
	bad := [][2]string{{"bark", ""}, {"bark", "https://api.day.app"}, {"ntfy", "ftp://x/y"}, {"sms", "https://x/y"}, {"bark", "::"}}
	for _, in := range bad {
		if _, err := Validate(in[0], in[1]); !errors.Is(err, ErrInvalidChannel) {
			t.Errorf("%v accepted", in)
		}
	}
}

func TestSend(t *testing.T) {
	var gotPath, gotBody, gotTitle, gotCT string
	var status = http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody, gotTitle, gotCT = string(b), r.Header.Get("Title"), r.Header.Get("Content-Type")
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s := New()
	msg := Message{Title: "Return by Friday", Body: "Wool coat", URL: "https://w/items/1"}

	if err := s.Send(context.Background(), "bark", srv.URL+"/KEY123", msg); err != nil {
		t.Fatal(err)
	}
	var payload map[string]string
	_ = json.Unmarshal([]byte(gotBody), &payload)
	if gotPath != "/push" || payload["device_key"] != "KEY123" || payload["title"] != msg.Title || payload["url"] != msg.URL || gotCT == "" {
		t.Errorf("bark: path=%s payload=%v", gotPath, payload)
	}

	if err := s.Send(context.Background(), "ntfy", srv.URL+"/wardrobe", msg); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/wardrobe" || gotBody != "Wool coat" || gotTitle != msg.Title {
		t.Errorf("ntfy: %s %q %q", gotPath, gotBody, gotTitle)
	}

	status = http.StatusForbidden
	if err := s.Send(context.Background(), "ntfy", srv.URL+"/t", msg); err == nil {
		t.Error("non-2xx accepted")
	}
	if err := s.Send(context.Background(), "sms", srv.URL, msg); !errors.Is(err, ErrInvalidChannel) {
		t.Error("unknown kind")
	}
	if err := s.Send(context.Background(), "bark", "http://127.0.0.1:1/k", msg); err == nil {
		t.Error("unreachable host")
	}
	if err := s.Send(context.Background(), "bark", "::bad", msg); err == nil {
		t.Error("bad url")
	}
	if err := s.Send(context.Background(), "ntfy", "::bad", msg); err == nil {
		t.Error("bad ntfy url")
	}
}
