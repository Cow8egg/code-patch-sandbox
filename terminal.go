package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// printable neutralizes escape sequences, so patched code cannot repaint the
// reviewer's terminal or hide a failed check.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

func short(s string) string {
	if r := []rune(s); len(r) > 90 {
		s = string(r[:90]) + "…"
	}
	return strconv.Quote(s)
}

func heading(w io.Writer, r report) {
	fmt.Fprintf(w, "%s · %s\n", r.Task.Name, printable(r.Task.Description))
}

func row(w io.Writer, r result) {
	fmt.Fprintf(w, "  %-15s %-9s %6d ms  %s", r.Candidate, r.Status, r.TotalMS, printable(r.Reason))
	if len(r.Events) > 0 {
		fmt.Fprintf(w, " [%s]", strings.Join(r.Events, ", "))
	}
	fmt.Fprintln(w)
}

func printSummary(w io.Writer, rep report) {
	heading(w, rep)
	for _, r := range rep.Results {
		row(w, r)
	}
}

func printDetail(w io.Writer, rep report) {
	heading(w, rep)
	for _, r := range rep.Results {
		row(w, r)
		for _, c := range r.Commands {
			fmt.Fprintf(w, "    self-reported  exit %-3d %s\n", c.Exit, printable(strings.Join(c.Argv, " ")))
			if c.Exit != 0 {
				fmt.Fprintf(w, "      %s\n", strings.ReplaceAll(strings.TrimSpace(printable(c.Output)), "\n", "\n      "))
			}
		}
		for _, c := range r.Checks {
			if c.Pass {
				fmt.Fprintf(w, "    pass  %s\n", c.Name)
				continue
			}
			fmt.Fprintf(w, "    FAIL  %s\n          want %s (exit %d)\n          got  %s (exit %d)\n", c.Name, short(c.Want), c.WantExit, short(c.Got), c.GotExit)
			if lines := strings.Split(strings.TrimSpace(c.Stderr), "\n"); lines[0] != "" {
				fmt.Fprintf(w, "          %s\n", printable(lines[len(lines)-1]))
			}
		}
	}
}
