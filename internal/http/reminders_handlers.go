package http

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/notify"
	"github.com/susaluj/wardrobe/internal/reminders"
)

type remindersData struct {
	Open      []reminders.Reminder
	Upcoming  []reminders.Reminder
	Form      form
	Today     string
	TodayDate time.Time
	Lookups   lookups
}

//i18n:keys flash.reminder_added flash.reminder_done flash.reminder_removed
func (s *Server) remindersPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	today := s.today()
	if err := s.deps.Reminders.Sync(r.Context(), today); err != nil {
		s.serverError(w, r, err)
		return
	}
	open, err := s.deps.Reminders.Open(r.Context(), today, 7)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	up, err := s.deps.Reminders.Upcoming(r.Context(), today)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l, err := s.lookups(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "reminders", remindersData{Open: open, Upcoming: up, Form: f, Today: today.Format("2006-01-02"), TodayDate: today, Lookups: l})
}

func (s *Server) handleReminders(w http.ResponseWriter, r *http.Request) {
	s.remindersPage(w, r, http.StatusOK, form{Values: map[string]string{"who": "me"}, Errors: map[string]string{}})
}

func (s *Server) handleReminderCreate(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "title", "due_on", "repeat", "who")
	requireFields(&f, "title", "due_on")
	due, ok := parseDate(f.Value("due_on"))
	if !ok {
		f.fail("due_on", "form.error.date")
	}
	rem := &reminders.Reminder{Title: f.Value("title")}
	if f.Value("repeat") == "yearly" {
		rem.Repeat = "yearly"
	}
	if f.Value("who") != "all" {
		id := currentUser(r.Context()).ID
		rem.UserID = &id
	}
	if !f.HasErrors() {
		rem.DueOn = *due
		if err := s.deps.Reminders.Create(r.Context(), rem); err != nil {
			if errors.Is(err, reminders.ErrInvalidInput) {
				f.fail("title", "form.error.required")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
	}
	if f.HasErrors() {
		s.remindersPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.setFlash(w, "flash.reminder_added")
	http.Redirect(w, r, "/reminders", http.StatusSeeOther)
}

func (s *Server) handleReminderDone(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Reminders.Done(r.Context(), id)
	switch {
	case errors.Is(err, reminders.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.reminder_done")
	http.Redirect(w, r, backTo(r, "/reminders"), http.StatusSeeOther)
}

func (s *Server) handleReminderDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Reminders.Delete(r.Context(), id)
	switch {
	case errors.Is(err, reminders.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.reminder_removed")
	http.Redirect(w, r, "/reminders", http.StatusSeeOther)
}

type channelsData struct {
	Channels []reminders.Channel
	Kinds    []string
	Form     form
}

//i18n:keys flash.channel_added flash.channel_removed flash.channel_tested flash.error.channel_test form.error.channel_url
func (s *Server) channelsPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	uid := currentUser(r.Context()).ID
	list, err := s.deps.Reminders.Channels(r.Context(), &uid)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "channels", channelsData{Channels: list, Kinds: notify.Kinds, Form: f})
}

func (s *Server) handleChannels(w http.ResponseWriter, r *http.Request) {
	s.channelsPage(w, r, http.StatusOK, form{Values: map[string]string{"kind": "bark"}, Errors: map[string]string{}})
}

func (s *Server) handleChannelCreate(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "kind", "url")
	requireFields(&f, "url")
	if !f.HasErrors() {
		_, err := s.deps.Reminders.AddChannel(r.Context(), currentUser(r.Context()).ID, f.Value("kind"), f.Value("url"))
		switch {
		case errors.Is(err, reminders.ErrInvalidInput):
			f.fail("url", "form.error.channel_url")
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.channelsPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.setFlash(w, "flash.channel_added")
	http.Redirect(w, r, "/account/notifications", http.StatusSeeOther)
}

func (s *Server) channelID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) handleChannelDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.channelID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Reminders.RemoveChannel(r.Context(), currentUser(r.Context()).ID, id)
	switch {
	case errors.Is(err, reminders.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.channel_removed")
	http.Redirect(w, r, "/account/notifications", http.StatusSeeOther)
}

//i18n:keys notify.test.title notify.test.body
func (s *Server) handleChannelTest(w http.ResponseWriter, r *http.Request) {
	id, ok := s.channelID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	loc := s.deps.Bundle.Localizer(s.deps.Bundle.Match(currentUser(r.Context()).Locale, s.householdLocale().String()))
	msg := notify.Message{Title: loc.T("notify.test.title"), Body: loc.T("notify.test.body"), URL: s.deps.BaseURL}
	err := s.deps.Reminders.Test(r.Context(), currentUser(r.Context()).ID, id, msg)
	switch {
	case errors.Is(err, reminders.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.deps.Log.WarnContext(r.Context(), "channel test failed", "err", err)
		s.setFlash(w, "flash.error.channel_test")
	default:
		s.setFlash(w, "flash.channel_tested")
	}
	http.Redirect(w, r, "/account/notifications", http.StatusSeeOther)
}
