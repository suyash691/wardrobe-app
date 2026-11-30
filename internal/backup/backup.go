package backup

import (
	"archive/zip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	dbEntry     = "wardrobe.db"
	uploadsRoot = "uploads/"
)

// Write streams a zip to w: a VACUUM INTO copy of the database (consistent
// even while the app writes) and every file under uploadDir.
func Write(ctx context.Context, db *sql.DB, uploadDir string, w io.Writer) error {
	tmp, err := os.MkdirTemp("", "wardrobe-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	snap := filepath.Join(tmp, dbEntry)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, snap); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}

	zw := zip.NewWriter(w)
	if err := addFile(zw, snap, dbEntry); err != nil {
		return err
	}
	err = filepath.WalkDir(uploadDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == uploadDir {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(uploadDir, path)
		if err != nil {
			return err
		}
		return addFile(zw, path, uploadsRoot+filepath.ToSlash(rel))
	})
	if err != nil {
		return err
	}
	return zw.Close()
}

func addFile(zw *zip.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = name
	hdr.Method = zip.Deflate
	if strings.HasSuffix(name, ".jpg") {
		hdr.Method = zip.Store
	}
	dst, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, f)
	return err
}

// Rotate writes a timestamped backup into dir and deletes the oldest ones
// beyond keep. It returns the new file's path.
func Rotate(ctx context.Context, db *sql.DB, uploadDir, dir string, now time.Time, keep int) (string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "wardrobe-"+now.UTC().Format("20060102-150405")+".zip")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o640)
	if err != nil {
		return "", err
	}
	if err := Write(ctx, db, uploadDir, f); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	old, err := List(dir)
	if err != nil {
		return name, err
	}
	for i := keep; i < len(old); i++ {
		_ = os.Remove(filepath.Join(dir, old[i].Name()))
	}
	return name, nil
}

// List returns backups newest first.
func List(dir string) ([]os.FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []os.FileInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "wardrobe-") || !strings.HasSuffix(e.Name(), ".zip") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() > out[j].Name() })
	return out, nil
}

// Restore unpacks a backup zip into dataDir, replacing the database and
// uploads. It must run while the server is stopped; the CLI calls it.
func Restore(zipPath, dataDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	var hasDB bool
	for _, f := range zr.File {
		if f.Name == dbEntry {
			hasDB = true
		}
	}
	if !hasDB {
		return fmt.Errorf("%s: no %s entry", zipPath, dbEntry)
	}
	staging := filepath.Join(dataDir, ".restore")
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(filepath.Join(staging, "uploads"), 0o750); err != nil {
		return err
	}
	for _, f := range zr.File {
		var dst string
		switch {
		case f.Name == dbEntry:
			dst = filepath.Join(staging, dbEntry)
		case strings.HasPrefix(f.Name, uploadsRoot):
			rel := filepath.FromSlash(strings.TrimPrefix(f.Name, uploadsRoot))
			if rel == "" || strings.Contains(rel, "..") {
				continue
			}
			dst = filepath.Join(staging, "uploads", rel)
		default:
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if err := extract(f, dst); err != nil {
			return err
		}
	}
	for _, name := range []string{"wardrobe.db", "wardrobe.db-wal", "wardrobe.db-shm"} {
		_ = os.Remove(filepath.Join(dataDir, name))
	}
	if err := os.Rename(filepath.Join(staging, dbEntry), filepath.Join(dataDir, "wardrobe.db")); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(dataDir, "uploads"))
	if err := os.Rename(filepath.Join(staging, "uploads"), filepath.Join(dataDir, "uploads")); err != nil {
		return err
	}
	return os.RemoveAll(staging)
}

func extract(f *zip.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return err
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
