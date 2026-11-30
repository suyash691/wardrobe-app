package http

import (
	"html/template"
	"net/http"
	"strconv"
)

type label struct {
	Title string
	Sub   string
	URL   string
	QR    template.URL
}

type labelsData struct {
	Labels []label
	Kind   string
}

// handleLabels renders a print sheet of QR labels for storage boxes
// (?kind=locations) or selected items (?kind=items&ids=1,2). Each QR opens
// the filtered list or the item page.
func (s *Server) handleLabels(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	var labels []label
	switch kind {
	case "items":
		for _, v := range r.URL.Query()["ids"] {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				continue
			}
			it, err := s.deps.Items.Get(r.Context(), id)
			if err != nil {
				continue
			}
			u := s.absoluteURL(r, itemPath(it.ID))
			qr, err := qrDataURI(u)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			labels = append(labels, label{Title: it.Name, Sub: it.Brand, URL: u, QR: qr})
		}
	default:
		kind = "locations"
		locs, err := s.deps.Items.Locations(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		loc := s.deps.Bundle.Localizer(s.deps.Bundle.Match(userLocale(r), s.householdLocale().String()))
		for _, l := range locs {
			u := s.absoluteURL(r, "/items?location="+strconv.FormatInt(l.ID, 10))
			qr, err := qrDataURI(u)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			labels = append(labels, label{Title: l.Name, Sub: loc.T("location.kind." + l.Kind), URL: u, QR: qr})
		}
	}
	s.render(w, r, http.StatusOK, "labels", labelsData{Labels: labels, Kind: kind})
}
