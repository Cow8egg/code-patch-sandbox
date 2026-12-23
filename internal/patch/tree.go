package patch

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// File is one Git blob with its mode: 100644, 100755 or 120000 for a symlink.
type File struct {
	Path, Mode string
	Data       []byte
}

// Tree is a snapshot held in memory, so the controller never checks one out.
type Tree map[string]File

// Files returns entries in path order.
func (t Tree) Files() []File {
	out := make([]File, 0, len(t))
	for _, f := range t {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Digest covers every path, mode and byte in the tree.
func (t Tree) Digest() string {
	h := sha256.New()
	for _, f := range t.Files() {
		fmt.Fprintf(h, "%d %s %s %d\n", len(f.Path), f.Path, f.Mode, len(f.Data))
		h.Write(f.Data)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (t Tree) insideFile(file string) bool {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		if _, ok := t[dir]; ok {
			return true
		}
	}
	return false
}

func (t Tree) collides(file string) bool {
	for existing := range t {
		if strings.HasPrefix(existing, file+"/") {
			return true
		}
	}
	return t.insideFile(file)
}

// NewTree validates snapshot entries. Symlinks may only point inside the tree.
func NewTree(files []File) (Tree, error) {
	t := make(Tree, len(files))
	for _, f := range files {
		if f.Path == "" || path.Clean(f.Path) != f.Path || path.IsAbs(f.Path) || strings.ContainsRune(f.Path, 0) {
			return nil, fmt.Errorf("unsafe snapshot path")
		}
		for _, part := range strings.Split(f.Path, "/") {
			if part == ".." || strings.EqualFold(part, ".git") {
				return nil, fmt.Errorf("unsafe snapshot path")
			}
		}
		switch f.Mode {
		case "100644", "100755":
		case "120000":
			target := string(f.Data)
			resolved := path.Join(path.Dir(f.Path), target)
			if target == "" || path.IsAbs(target) || resolved == ".." || strings.HasPrefix(resolved, "../") {
				return nil, fmt.Errorf("snapshot symlink leaves the tree")
			}
		default:
			return nil, fmt.Errorf("unsupported snapshot entry (submodule?)")
		}
		if _, dup := t[f.Path]; dup {
			return nil, fmt.Errorf("duplicate snapshot path")
		}
		t[f.Path] = f
	}
	for name := range t {
		if t.insideFile(name) {
			return nil, fmt.Errorf("snapshot path is both a file and a directory")
		}
	}
	return t, nil
}

// Write creates a private checkout. An existing directory means the environment
// was reused, so it fails closed. Symlinks come last so no write can follow one.
func (t Tree) Write(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return fmt.Errorf("checkout unavailable or reused")
	}
	for _, links := range []bool{false, true} {
		for _, f := range t.Files() {
			if (f.Mode == "120000") != links {
				continue
			}
			name := filepath.Join(dir, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
				return err
			}
			if links {
				if err := os.Symlink(string(f.Data), name); err != nil {
					return err
				}
				continue
			}
			mode := os.FileMode(0600)
			if f.Mode == "100755" {
				mode = 0700
			}
			if err := WriteNew(name, f.Data, mode); err != nil {
				return err
			}
		}
	}
	return nil
}

// WriteNew creates a file and refuses to reuse or follow an existing entry.
func WriteNew(name string, data []byte, mode os.FileMode) error {
	w, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	if e := w.Close(); err == nil {
		err = e
	}
	return err
}

// Reread loads the same paths back from disk. Bytes, modes and links that changed
// since Write produce a different digest. A missing or replaced entry is an error.
func (t Tree) Reread(dir string) (Tree, error) {
	out := make(Tree, len(t))
	for _, f := range t.Files() {
		name := filepath.Join(dir, filepath.FromSlash(f.Path))
		info, err := os.Lstat(name)
		if err != nil {
			return nil, fmt.Errorf("checkout entry missing")
		}
		got := File{Path: f.Path, Mode: "100644"}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, e := os.Readlink(name)
			if e != nil {
				return nil, e
			}
			got.Mode, got.Data = "120000", []byte(target)
		case info.Mode().IsRegular():
			if info.Mode()&0100 != 0 {
				got.Mode = "100755"
			}
			r, e := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if e != nil {
				return nil, fmt.Errorf("checkout entry unreadable")
			}
			got.Data, e = io.ReadAll(io.LimitReader(r, int64(len(f.Data))+1))
			r.Close()
			if e != nil {
				return nil, e
			}
		default:
			return nil, fmt.Errorf("checkout entry replaced")
		}
		out[f.Path] = got
	}
	return out, nil
}
