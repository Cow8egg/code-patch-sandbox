package tests

import (
	"strings"
	"testing"
	"text/template"
)

func TestThreshold(t *testing.T) {
	view := template.Must(template.ParseFiles("../views/shipping.tmpl"))
	for cents, want := range map[int]string{4999: "4.90", 5000: "FREE"} {
		var got strings.Builder
		if err := view.Execute(&got, cents); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(got.String()) != want {
			t.Errorf("%d cents: got %q, want %q", cents, got.String(), want)
		}
	}
}
