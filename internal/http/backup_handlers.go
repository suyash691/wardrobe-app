package http

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/susaluj/wardrobe/internal/backup"
	"github.com/susaluj/wardrobe/internal/items"
)

type backupData struct {
	Backups []os.FileInfo
	Result  *backup.ImportResult
	Form    form
}

//i18n:keys flash.backup_written flash.error.import_header
func (s *Server) backupPage(w http.ResponseWriter, r *http.Request, status int, res *backup.ImportResult, f form) {
	list, err := backup.List(s.deps.BackupDir)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "backup", backupData{Backups: list, Result: res, Form: f})
}

func (s *Server) handleBackupPage(w http.ResponseWriter, r *http.Request) {
	s.backupPage(w, r, http.StatusOK, nil, form{Values: map[string]string{}, Errors: map[string]string{}})
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := "wardrobe-" + s.deps.Clock.Now().UTC().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if err := backup.Write(r.Context(), s.deps.DB, s.deps.Images.Root, w); err != nil {
		s.deps.Log.ErrorContext(r.Context(), "backup download", "err", err)
	}
}

func (s *Server) handleBackupNow(w http.ResponseWriter, r *http.Request) {
	if _, err := backup.Rotate(r.Context(), s.deps.DB, s.deps.Images.Root, s.deps.BackupDir, s.deps.Clock.Now(), s.deps.KeepBackups); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.backup_written")
	http.Redirect(w, r, "/admin/backup", http.StatusSeeOther)
}

// handleBackupFile serves a stored backup; the name is validated against
// the directory listing so no path can escape.
func (s *Server) handleBackupFile(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.URL.Query().Get("name"))
	list, err := backup.List(s.deps.BackupDir)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	backupDirAbs, err := filepath.Abs(s.deps.BackupDir)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	for _, fi := range list {
		if fi.Name() == name {
			candidate := filepath.Join(s.deps.BackupDir, fi.Name())
			candidateAbs, err := filepath.Abs(candidate)
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			rel, err := filepath.Rel(backupDirAbs, candidateAbs)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
				http.NotFound(w, r)
				return
			}

			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="`+fi.Name()+`"`)
			http.ServeFile(w, r, candidateAbs)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) csvLookup(r *http.Request) (backup.Lookup, error) {
	l, err := s.lookups(r)
	if err != nil {
		return backup.Lookup{}, err
	}
	lk := backup.Lookup{CategoryKey: map[int64]string{}, CategoryByID: map[string]int64{}, UserEmail: map[int64]string{}, UserByEmail: map[string]int64{}, LocationName: map[int64]string{}, LocationByNm: map[string]int64{}}
	for _, c := range l.Categories {
		lk.CategoryKey[c.ID] = c.Key
		lk.CategoryByID[c.Key] = c.ID
	}
	for _, u := range l.Users {
		lk.UserEmail[u.ID] = u.Email
		lk.UserByEmail[u.Email] = u.ID
	}
	for _, x := range l.Locations {
		lk.LocationName[x.ID] = x.Name
		lk.LocationByNm[strings.ToLower(x.Name)] = x.ID
	}
	return lk, nil
}

func (s *Server) handleCSVExport(w http.ResponseWriter, r *http.Request) {
	list, _, err := s.deps.Items.List(r.Context(), items.Filter{Sort: "oldest", Limit: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	lk, err := s.csvLookup(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="wardrobe-items.csv"`)
	if err := backup.WriteCSV(w, list, lk); err != nil {
		s.deps.Log.ErrorContext(r.Context(), "csv export", "err", err)
	}
}

func (s *Server) handleCSVImport(w http.ResponseWriter, r *http.Request) {
	f := form{Values: map[string]string{}, Errors: map[string]string{}}
	if r.MultipartForm == nil || len(r.MultipartForm.File["csv"]) == 0 {
		f.fail("csv", "form.error.required")
		s.backupPage(w, r, http.StatusUnprocessableEntity, nil, f)
		return
	}
	file, err := r.MultipartForm.File["csv"][0].Open()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer file.Close()
	lk, err := s.csvLookup(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	res, err := backup.ReadCSV(r.Context(), file, lk, currentUser(r.Context()).ID, s.deps.Items.Create)
	if err != nil {
		if errors.Is(err, backup.ErrBadHeader) {
			f.fail("csv", "flash.error.import_header")
		} else {
			f.fail("csv", "form.error.photo_invalid")
		}
		s.backupPage(w, r, http.StatusUnprocessableEntity, nil, f)
		return
	}
	if res.Created > 0 {
		s.record(r, "import", "item", 0, strconv.Itoa(res.Created))
	}
	s.backupPage(w, r, http.StatusOK, res, f)
}
