// Package images turns an uploaded photo into a bounded, metadata-free
// JPEG plus a thumbnail on disk.
package images

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"

	"github.com/disintegration/imaging"
	_ "golang.org/x/image/webp"
)

const (
	MaxEdge   = 1600
	ThumbEdge = 400
	Quality   = 85
)

var ErrTooLarge = errors.New("image too large")
var ErrNotImage = errors.New("not an image")

type Result struct {
	Path, ThumbPath string
	Width, Height   int
	// Colors are the detected palette keys, most common first.
	Colors []string
}

type Store struct {
	Root     string
	MaxBytes int64
}

// Save decodes r (JPEG, PNG, GIF or WebP), applies EXIF orientation, drops
// all metadata by re-encoding, and writes <dir>/<name>.jpg and
// <dir>/<name>_thumb.jpg under Root. Returned paths are relative to Root.
func (s Store) Save(r io.Reader, dir, name string) (*Result, error) {
	limited := io.LimitReader(r, s.MaxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.MaxBytes {
		return nil, ErrTooLarge
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotImage, err)
	}
	img = imaging.Fit(img, MaxEdge, MaxEdge, imaging.Lanczos)
	thumb := imaging.Fill(img, ThumbEdge, ThumbEdge, imaging.Center, imaging.Lanczos)

	absDir := filepath.Join(s.Root, dir)
	if err := os.MkdirAll(absDir, 0o750); err != nil {
		return nil, err
	}
	res := &Result{
		Path:      filepath.ToSlash(filepath.Join(dir, name+".jpg")),
		ThumbPath: filepath.ToSlash(filepath.Join(dir, name+"_thumb.jpg")),
		Width:     img.Bounds().Dx(),
		Height:    img.Bounds().Dy(),
		Colors:    DominantColors(thumb, 3),
	}
	if err := writeJPEG(filepath.Join(s.Root, res.Path), img); err != nil {
		return nil, err
	}
	if err := writeJPEG(filepath.Join(s.Root, res.ThumbPath), thumb); err != nil {
		_ = os.Remove(filepath.Join(s.Root, res.Path))
		return nil, err
	}
	return res, nil
}

func writeJPEG(path string, img image.Image) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: Quality}); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	return f.Close()
}

func (s Store) Remove(paths ...string) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		_ = os.Remove(filepath.Join(s.Root, filepath.FromSlash(p)))
	}
}

// Open resolves a stored relative path, refusing anything that escapes Root.
func (s Store) Open(rel string) (*os.File, error) {
	abs := filepath.Join(s.Root, filepath.FromSlash(rel))
	root, _ := filepath.Abs(s.Root)
	full, _ := filepath.Abs(abs)
	if len(full) <= len(root) || full[:len(root)] != root || full[len(root)] != filepath.Separator {
		return nil, os.ErrNotExist
	}
	return os.Open(full)
}
