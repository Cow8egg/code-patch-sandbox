// Package patch parses a strict Git diff dialect and applies it to an in-memory tree.
// The controller and the worker both use it, so each can reconstruct the approved
// tree from the original snapshot without trusting files the other one wrote.
package patch

import (
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxBytes bounds the diff text. Larger proposals are refused, never truncated.
const MaxBytes = 1 << 20

var (
	safePath   = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*$`)
	indexLine  = regexp.MustCompile(`^index ([0-9a-f]{4,64})\.\.([0-9a-f]{4,64})(?: (100644|100755))?$`)
	hunkHeader = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)
)

// Refusal explains a rejected diff by line number. It never repeats diff contents.
type Refusal struct {
	Line int
	Why  string
}

func (r *Refusal) Error() string {
	if r.Line == 0 {
		return r.Why
	}
	return fmt.Sprintf("%s (diff line %d)", r.Why, r.Line)
}

// Kinds of change.
const (
	Modify = "modify"
	Add    = "add"
	Delete = "delete"
)

// Line is one hunk line. Text keeps its newline unless the diff marks its absence.
type Line struct {
	Op   byte
	Text string
}

// Hunk is one contiguous edit with exact positions. No fuzz or offset is applied.
type Hunk struct {
	OldStart, OldLines, NewStart, NewLines int
	Lines                                  []Line
}

// Change is every edit to one path.
type Change struct {
	Path, Kind, Mode string
	OldID, NewID     string
	Hunks            []Hunk
}

// ValidDirectory reports whether a path is a plain relative directory or file name.
func ValidDirectory(p string) bool { return safePath.MatchString(p) }

type parser struct {
	lines []string
	at    int
}

func (p *parser) refuse(why string) error { return &Refusal{p.at + 1, why} }
func (p *parser) peek() string {
	if p.at < len(p.lines) {
		return p.lines[p.at]
	}
	return ""
}
func (p *parser) take(prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(p.peek(), prefix)
	if ok {
		p.at++
	}
	return rest, ok
}

// Parse accepts text modifications, additions and deletions. Renames, copies, mode
// changes, symlinks, submodules, binary data, hidden names and traversal are refused.
func Parse(data string) ([]Change, error) {
	switch {
	case len(data) > MaxBytes:
		return nil, &Refusal{0, "diff exceeds 1 MiB"}
	case !utf8.ValidString(data) || strings.ContainsAny(data, "\x00\r"):
		return nil, &Refusal{0, "diff must be UTF-8 text with LF endings"}
	case !strings.HasSuffix(data, "\n"):
		return nil, &Refusal{0, "diff is empty or truncated"}
	}
	p := &parser{lines: strings.Split(strings.TrimSuffix(data, "\n"), "\n")}
	seen := map[string]bool{}
	var out []Change
	for p.at < len(p.lines) {
		c, err := p.file()
		if err != nil {
			return nil, err
		}
		if seen[c.Path] {
			return nil, p.refuse("duplicate file")
		}
		seen[c.Path] = true
		out = append(out, c)
	}
	return out, nil
}

func (p *parser) file() (Change, error) {
	c := Change{Kind: Modify}
	git, header := p.take("diff --git ")
	if header {
		if mode, ok := p.take("new file mode "); ok {
			c.Kind, c.Mode = Add, mode
		} else if mode, ok := p.take("deleted file mode "); ok {
			c.Kind, c.Mode = Delete, mode
		}
		if c.Kind != Modify && c.Mode != "100644" && c.Mode != "100755" {
			p.at--
			return c, p.refuse("unsupported file type")
		}
		if strings.HasPrefix(p.peek(), "index ") {
			m := indexLine.FindStringSubmatch(p.peek())
			if m == nil || (c.Kind == Modify) != (m[3] != "") {
				return c, p.refuse("unsupported file type")
			}
			c.OldID, c.NewID = m[1], m[2]
			if c.Kind == Modify {
				c.Mode = m[3]
			}
			p.at++
		}
	}
	before, ok := p.take("--- ")
	if !ok {
		return c, p.refuse("expected a text file header (renames, mode changes and binary data are unsupported)")
	}
	after, ok := p.take("+++ ")
	if !ok {
		return c, p.refuse("expected a text file header")
	}
	p.at--
	old, oldOK := strings.CutPrefix(before, "a/")
	next, nextOK := strings.CutPrefix(after, "b/")
	switch c.Kind {
	case Add:
		old, oldOK = next, before == "/dev/null"
	case Delete:
		next, nextOK = old, after == "/dev/null"
	}
	if !oldOK || !nextOK || old != next || (header && git != "a/"+old+" b/"+old) {
		return c, p.refuse("inconsistent file names")
	}
	if !safePath.MatchString(old) {
		return c, p.refuse("hidden or unsafe path")
	}
	c.Path = old
	p.at++
	for strings.HasPrefix(p.peek(), "@@") {
		h, err := p.hunk()
		if err != nil {
			return c, err
		}
		c.Hunks = append(c.Hunks, h)
	}
	for _, h := range c.Hunks {
		for _, l := range h.Lines {
			if l.Op != ' ' {
				return c, nil
			}
		}
	}
	return c, p.refuse("no content change")
}

func (p *parser) hunk() (Hunk, error) {
	var h Hunk
	m := hunkHeader.FindStringSubmatch(p.peek())
	if m == nil {
		return h, p.refuse("malformed hunk header")
	}
	for i, field := range []*int{&h.OldStart, &h.OldLines, &h.NewStart, &h.NewLines} {
		if m[i+1] == "" {
			*field = 1
			continue
		}
		v, err := strconv.ParseUint(m[i+1], 10, 24)
		if err != nil {
			return h, p.refuse("malformed hunk header")
		}
		*field = int(v)
	}
	p.at++
	old, next := h.OldLines, h.NewLines
	for old > 0 || next > 0 {
		s := p.peek()
		if s == "" {
			return h, p.refuse("hunk is shorter than its header")
		}
		switch s[0] {
		case '+':
			next--
		case '-':
			old--
		case ' ':
			old--
			next--
		case '\\':
			if err := p.noNewline(&h); err != nil {
				return h, err
			}
			continue
		default:
			return h, p.refuse("unexpected hunk line")
		}
		if old < 0 || next < 0 {
			return h, p.refuse("hunk is longer than its header")
		}
		h.Lines = append(h.Lines, Line{s[0], s[1:] + "\n"})
		p.at++
	}
	if strings.HasPrefix(p.peek(), "\\") {
		return h, p.noNewline(&h)
	}
	return h, nil
}

func (p *parser) noNewline(h *Hunk) error {
	if p.peek() != `\ No newline at end of file` || len(h.Lines) == 0 {
		return p.refuse("unexpected hunk line")
	}
	last := &h.Lines[len(h.Lines)-1]
	if !strings.HasSuffix(last.Text, "\n") {
		return p.refuse("unexpected hunk line")
	}
	last.Text = strings.TrimSuffix(last.Text, "\n")
	p.at++
	return nil
}

// Totals counts added and removed lines.
func Totals(changes []Change) (added, removed int) {
	for _, c := range changes {
		for _, h := range c.Hunks {
			for _, l := range h.Lines {
				switch l.Op {
				case '+':
					added++
				case '-':
					removed++
				}
			}
		}
	}
	return
}

func matchesID(data []byte, id string) bool {
	head := fmt.Appendf(nil, "blob %d\x00", len(data))
	blob := append(head, data...)
	return strings.HasPrefix(fmt.Sprintf("%x", sha1.Sum(blob)), id) || strings.HasPrefix(fmt.Sprintf("%x", sha256.Sum256(blob)), id)
}

// Apply returns a new tree. Context, positions and Git object ids must all match.
// The input tree is never modified.
func Apply(base Tree, changes []Change) (Tree, error) {
	out := make(Tree, len(base)+len(changes))
	for k, v := range base {
		out[k] = v
	}
	for _, c := range changes {
		file, exists := base[c.Path]
		if c.Kind == Add {
			if exists || out.collides(c.Path) {
				return nil, &Refusal{0, "added path already exists"}
			}
			file = File{Path: c.Path, Mode: c.Mode}
		} else if !exists || (file.Mode != "100644" && file.Mode != "100755") {
			return nil, &Refusal{0, "stale base: file is not in the snapshot"}
		} else if c.Mode != "" && c.Mode != file.Mode {
			return nil, &Refusal{0, "stale base: file mode differs"}
		}
		if c.OldID != "" && c.Kind != Add && !matchesID(file.Data, c.OldID) {
			return nil, &Refusal{0, "stale base: file differs from the one the diff was made against"}
		}
		data, err := rewrite(string(file.Data), c.Hunks)
		if err != nil {
			return nil, err
		}
		if c.Kind == Delete {
			if data != "" {
				return nil, &Refusal{0, "deletion leaves content behind"}
			}
			delete(out, c.Path)
			continue
		}
		file.Data = []byte(data)
		if c.NewID != "" && !matchesID(file.Data, c.NewID) {
			return nil, &Refusal{0, "result differs from the object id in the diff"}
		}
		out[c.Path] = file
	}
	return out, nil
}

func rewrite(old string, hunks []Hunk) (string, error) {
	var lines []string
	if old != "" {
		lines = strings.SplitAfter(old, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}
	var out []string
	at := 0
	for _, h := range hunks {
		start, next := h.OldStart, h.NewStart
		if h.OldLines > 0 {
			start--
		}
		if h.NewLines > 0 {
			next--
		}
		if start < at || start > len(lines) {
			return "", &Refusal{0, "stale base: hunk position is outside the file"}
		}
		out = append(out, lines[at:start]...)
		at = start
		if len(out) != next {
			return "", &Refusal{0, "hunk positions are inconsistent"}
		}
		for _, l := range h.Lines {
			if l.Op != '+' {
				if at >= len(lines) || lines[at] != l.Text {
					return "", &Refusal{0, "stale base: context does not match"}
				}
				at++
			}
			if l.Op != '-' {
				out = append(out, l.Text)
			}
		}
	}
	out = append(out, lines[at:]...)
	for i, l := range out {
		if i < len(out)-1 && !strings.HasSuffix(l, "\n") {
			return "", &Refusal{0, "missing newline inside the file"}
		}
	}
	return strings.Join(out, ""), nil
}
