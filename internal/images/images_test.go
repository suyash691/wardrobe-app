package images

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSave(t *testing.T) {
	root := t.TempDir()
	s := Store{Root: root, MaxBytes: 5 << 20}
	res, err := s.Save(bytes.NewReader(pngBytes(t, 3200, 1600)), "items/1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != MaxEdge || res.Height != MaxEdge/2 {
		t.Errorf("size = %dx%d", res.Width, res.Height)
	}
	if res.Path != "items/1/p1.jpg" || res.ThumbPath != "items/1/p1_thumb.jpg" || len(res.Colors) == 0 {
		t.Errorf("paths = %+v", res)
	}
	for _, p := range []string{res.Path, res.ThumbPath} {
		f, err := s.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(f)
		_ = f.Close()
		if err != nil || format != "jpeg" {
			t.Errorf("%s: %s %v", p, format, err)
		}
		if strings.HasSuffix(p, "_thumb.jpg") && (cfg.Width != ThumbEdge || cfg.Height != ThumbEdge) {
			t.Errorf("thumb = %dx%d", cfg.Width, cfg.Height)
		}
	}

	small := pngBytes(t, 50, 40)
	res, err = s.Save(bytes.NewReader(small), "items/1", "p2")
	if err != nil || res.Width != 50 || res.Height != 40 {
		t.Errorf("small upscaled: %+v %v", res, err)
	}

	var jpg bytes.Buffer
	_ = jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 10, 10)), nil)
	if _, err := s.Save(&jpg, "items/2", "g"); err != nil {
		t.Errorf("jpeg input: %v", err)
	}

	s.Remove(res.Path, res.ThumbPath, "")
	if _, err := os.Stat(filepath.Join(root, res.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Error("remove did not delete")
	}
}

func TestSave_rejects(t *testing.T) {
	s := Store{Root: t.TempDir(), MaxBytes: 100}
	if _, err := s.Save(bytes.NewReader(pngBytes(t, 200, 200)), "d", "big"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
	s.MaxBytes = 1 << 20
	if _, err := s.Save(strings.NewReader("not an image at all"), "d", "txt"); !errors.Is(err, ErrNotImage) {
		t.Errorf("not image: %v", err)
	}
	if _, err := s.Save(bytes.NewReader(pngBytes(t, 4, 4)), "", ""); err != nil {
		t.Errorf("empty names: %v", err)
	}
}

func TestSave_unwritableRoot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Store{Root: file, MaxBytes: 1 << 20}
	if _, err := s.Save(bytes.NewReader(pngBytes(t, 4, 4)), "d", "x"); err == nil {
		t.Error("expected mkdir failure")
	}
	s = Store{Root: t.TempDir(), MaxBytes: 1 << 20}
	if err := os.MkdirAll(filepath.Join(s.Root, "d", "x.jpg"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(bytes.NewReader(pngBytes(t, 4, 4)), "d", "x"); err == nil {
		t.Error("expected write failure when target is a directory")
	}
	if err := os.MkdirAll(filepath.Join(s.Root, "e", "y_thumb.jpg"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(bytes.NewReader(pngBytes(t, 4, 4)), "e", "y"); err == nil {
		t.Error("expected thumb write failure")
	}
	if _, err := os.Stat(filepath.Join(s.Root, "e", "y.jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Error("original not cleaned up after thumb failure")
	}
}

func TestOpen_traversal(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(outside)
	s := Store{Root: root}
	for _, p := range []string{"../outside.txt", "/etc/passwd", "", ".", "..", "a/../../outside.txt"} {
		if f, err := s.Open(p); err == nil {
			_ = f.Close()
			t.Errorf("Open(%q) succeeded", p)
		}
	}
}
