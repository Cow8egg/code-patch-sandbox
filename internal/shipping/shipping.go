// Package shipping defines the fixed, public fixture protocol. It contains no test oracle.
package shipping

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"text/template"
)

const (
	Path     = "views/shipping.tmpl"
	Original = "{{if gt . 5000}}FREE{{else}}4.90{{end}}"
	Fix      = "{{if ge . 5000}}FREE{{else}}4.90{{end}}"
	Partial  = "{{if eq . 5000}}FREE{{else}}4.90{{end}}"
	Stuck    = "{{range 1000000000}}{{end}}" + Fix
)

// Request is a private controller-to-worker message. Only reviewed expressions can run.
type Request struct {
	Phase  string
	Source string
	Patch  string
	Inputs []int
}

// Reply contains observations, never a merge decision.
type Reply struct {
	Hash               string
	Values             []string
	CPUSeconds         float64
	TimedOut, Canceled bool
}

// Digest identifies the approved one-file tree, including its relative path.
func Digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(Path+"\x00"+s+"\n"))) }

// Apply creates a private checkout from the snapshot and applies one exact replacement.
// An existing checkout means that the environment has been reused. Fail closed.
func Apply(dir string, r Request) (string, error) {
	if r.Source != Original || (r.Phase != "edit" && r.Phase != "evaluate") || len(r.Inputs) > 16 || (r.Phase == "edit" && len(r.Inputs) != 0) {
		return "", fmt.Errorf("unknown snapshot or request")
	}
	switch r.Patch {
	case Original, Fix, Partial, Stuck:
	default:
		return "", fmt.Errorf("expression outside fixture catalog")
	}
	root := filepath.Join(dir, "views")
	if err := os.Mkdir(root, 0700); err != nil {
		return "", fmt.Errorf("checkout unavailable or reused")
	}
	file := filepath.Join(dir, Path)
	if err := os.WriteFile(file, []byte(r.Source), 0600); err != nil {
		return "", err
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != Original {
		return "", fmt.Errorf("patch base mismatch")
	}
	if err = os.WriteFile(file, []byte(r.Patch), 0600); err != nil {
		return "", err
	}
	data, err = os.ReadFile(file)
	return string(data), err
}

// Observe executes the shipping view against a bounded batch of amounts in cents.
func Observe(view string, inputs []int) ([]string, error) {
	t, err := template.New("shipping").Parse(view)
	if err != nil {
		return nil, err
	}
	var values []string
	for _, cents := range inputs {
		var b bytes.Buffer
		if err = t.Execute(&b, cents); err != nil {
			return nil, err
		}
		values = append(values, b.String())
	}
	return values, nil
}
