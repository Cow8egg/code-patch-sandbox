package shipping

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreshCheckout(t *testing.T) {
	root := t.TempDir()
	req := Request{Source: Original, Patch: Fix, Phase: "edit"}
	if view, e := Apply(root, req); e != nil || view != Fix {
		t.Fatal(e)
	}
	if _, e := Apply(root, req); e == nil {
		t.Fatal("reused checkout")
	}
	clean := t.TempDir()
	marker := filepath.Join(root, "unapproved")
	if e := os.WriteFile(marker, []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	req.Phase = "evaluate"
	if _, e := Apply(clean, req); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(clean, "unapproved")); !os.IsNotExist(e) {
		t.Fatal("state crossed")
	}
	req.Patch = "{{.}}"
	if _, e := Apply(t.TempDir(), req); e == nil {
		t.Fatal("unknown patch")
	}
}

func TestNoFollow(t *testing.T) {
	d, other := t.TempDir(), t.TempDir()
	if err := os.Symlink(other, filepath.Join(d, "views")); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(d, Request{Source: Original, Patch: Fix, Phase: "edit"}); err == nil {
		t.Fatal("followed link")
	}
	if files, err := os.ReadDir(other); err != nil || len(files) != 0 {
		t.Fatal("modified original")
	}
}
