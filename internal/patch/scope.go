package patch

import (
	"path"
	"slices"
	"strings"
)

var protectedNames = []string{
	"test", "tests", "__tests__", "testdata", "spec", "specs", "ci", "vendor", "node_modules",
	"conftest.py", "pytest.ini", "tox.ini", "noxfile.py", "sitecustomize.py", "usercustomize.py",
	"makefile", "dockerfile",
}

var manifests = []string{
	"go.mod", "go.sum", "go.work", "package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml",
	"pom.xml", "build.gradle", "cargo.toml", "cargo.lock", "requirements.txt", "pyproject.toml",
	"setup.py", "setup.cfg", "poetry.lock", "uv.lock", "gemfile", "gemfile.lock",
}

// Manifest reports whether a path declares dependencies or build configuration.
func Manifest(file string) bool {
	return slices.Contains(manifests, strings.ToLower(path.Base(file)))
}

// Protected reports whether a name conventionally controls tests, builds or
// dependencies. The list is conservative and cannot recognize every convention,
// so a task must also name its own protected paths.
func Protected(file string) bool {
	for _, part := range strings.Split(strings.ToLower(file), "/") {
		if slices.Contains(protectedNames, part) || slices.Contains(manifests, part) {
			return true
		}
		if strings.HasPrefix(part, "test_") || strings.HasSuffix(part, ".pth") {
			return true
		}
		stem := strings.TrimSuffix(part, path.Ext(part))
		for _, suffix := range []string{"_test", ".test", "_spec", ".spec"} {
			if strings.HasSuffix(stem, suffix) {
				return true
			}
		}
	}
	return false
}

// Scope is what a task lets a proposal touch.
type Scope struct {
	Allow     []string // relative directories or exact files
	Protect   []string // relative directories or exact files, always wins over Allow
	AddRemove bool     // permit new and deleted files inside Allow
}

func within(file, root string) bool {
	return file == root || strings.HasPrefix(file, root+"/")
}

// Check validates every path before anything runs. One bad path refuses the whole diff.
func (s Scope) Check(changes []Change) error {
	if len(s.Allow) == 0 {
		return &Refusal{0, "no editable path declared"}
	}
	for _, c := range changes {
		folded := strings.ToLower(c.Path)
		protected := Protected(c.Path)
		for _, p := range s.Protect {
			protected = protected || within(folded, strings.ToLower(p))
		}
		if protected || !slices.ContainsFunc(s.Allow, func(root string) bool { return within(c.Path, root) }) {
			return &Refusal{0, "protected path"}
		}
		if c.Kind != Modify && !s.AddRemove {
			return &Refusal{0, "adding or deleting files is not permitted by this task"}
		}
	}
	return nil
}
