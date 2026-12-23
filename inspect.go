package main

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	safePath   = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*$`)
	indexLine  = regexp.MustCompile(`^index [0-9a-f]{4,64}\.\.[0-9a-f]{4,64} 100644$`)
	hunkHeader = regexp.MustCompile(`^@@ -[0-9]+(,[0-9]+)? \+[0-9]+(,[0-9]+)? @@( .*)?$`)
	refused    = errors.New("unsupported patch or protected path")
)

type counts struct{ Files, Added, Removed int }

// inspect accepts a deliberately narrow Git diff dialect for existing files.
// Only counts leave this function. Passing the scope check never grants execution.
func inspect(input io.Reader, allowed string) (counts, error) {
	data, err := io.ReadAll(io.LimitReader(input, 1<<20+1))
	if err != nil || len(data) > 1<<20 || !safePath.MatchString(allowed) || !utf8.Valid(data) || strings.ContainsAny(string(data), "\x00\r") || !strings.HasSuffix(string(data), "\n") {
		return counts{}, refused
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	seen := map[string]bool{}
	var out counts
	for len(lines) > 0 {
		if len(lines) < 6 {
			return counts{}, refused
		}
		file, ok := strings.CutPrefix(lines[2], "--- a/")
		if !ok || !safePath.MatchString(file) || !strings.HasPrefix(file, allowed+"/") || seen[file] || lines[0] != "diff --git a/"+file+" b/"+file || !indexLine.MatchString(lines[1]) || lines[3] != "+++ b/"+file {
			return counts{}, refused
		}
		for _, part := range strings.Split(strings.ToLower(file), "/") {
			switch part {
			case "test", "tests", "__tests__", "ci", "go.mod", "go.sum", "package.json", "package-lock.json", "pom.xml", "cargo.toml", "cargo.lock", "requirements.txt", "dockerfile":
				return counts{}, refused
			}
			if strings.HasSuffix(part, "_test.go") || strings.HasSuffix(part, ".test.js") || strings.HasSuffix(part, ".test.ts") {
				return counts{}, refused
			}
		}
		seen[file] = true
		out.Files++
		lines = lines[4:]
		changed := out.Added + out.Removed
		for len(lines) > 0 && strings.HasPrefix(lines[0], "@@") {
			m := hunkHeader.FindStringSubmatch(lines[0])
			if m == nil {
				return counts{}, refused
			}
			lines = lines[1:]
			n := [2]int{1, 1}
			for i, s := range m[1:3] {
				if s != "" {
					v, e := strconv.ParseUint(s[1:], 10, 20)
					if e != nil {
						return counts{}, refused
					}
					n[i] = int(v)
				}
			}
			for n[0] > 0 || n[1] > 0 {
				if len(lines) == 0 || len(lines[0]) == 0 {
					return counts{}, refused
				}
				switch lines[0][0] {
				case '+':
					out.Added++
					n[1]--
				case '-':
					out.Removed++
					n[0]--
				case ' ':
					n[0]--
					n[1]--
				default:
					return counts{}, refused
				}
				if n[0] < 0 || n[1] < 0 {
					return counts{}, refused
				}
				lines = lines[1:]
			}
		}
		if out.Added+out.Removed == changed {
			return counts{}, refused
		}
	}
	return out, nil
}

func inspectReport(input io.Reader, allowed string) error {
	c, err := inspect(input, allowed)
	if err != nil {
		return err
	}
	fmt.Printf("Scope only · %d files · +%d / -%d · no execution or merge approval\n", c.Files, c.Added, c.Removed)
	return nil
}
