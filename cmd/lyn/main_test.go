package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLynVersion(t *testing.T) {
	if v := lynVersion(); v == "" {
		t.Fatal("empty version")
	}
}

func TestScanTreeDetectsAtomicReplacement(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"site.yml", "content/index.md"} {
		file := filepath.Join(root, name)
		if err := os.WriteFile(file, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		before := scanTree(root)[file]
		tmp := file + ".tmp"
		if err := os.WriteFile(tmp, []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, file); err != nil {
			t.Fatal(err)
		}
		if scanTree(root)[file] == before {
			t.Errorf("missed replacement of %s", name)
		}
	}
}
