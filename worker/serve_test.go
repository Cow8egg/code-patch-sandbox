package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
)

func replay() protocol.Request {
	return protocol.Request{
		Token: strings.Repeat("t", 26), Stage: protocol.Evaluate, CommandSeconds: 3, OutputBytes: 1024,
		Snapshot: []patch.File{{Path: "views/fee.tmpl", Mode: "100644", Data: []byte("old\n")}},
		Patch:    "--- a/views/fee.tmpl\n+++ b/views/fee.tmpl\n@@ -1 +1 @@\n-old\n+new\n",
		Cases:    []protocol.Case{{Argv: []string{"/render", "views/fee.tmpl", "5000"}}},
	}
}

func TestSingleUseSession(t *testing.T) {
	ran := 0
	handler := session(func(*supervisor) func([]string, string) protocol.Output {
		return func(argv []string, _ string) protocol.Output {
			ran++
			return protocol.Output{Stdout: []byte(strings.Join(argv, " "))}
		}
	})
	send := func(change func(*protocol.Request)) *httptest.ResponseRecorder {
		req := replay()
		change(&req)
		data, _ := json.Marshal(req)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/observe", bytes.NewReader(data)))
		return w
	}
	for name, change := range map[string]func(*protocol.Request){
		"command":     func(r *protocol.Request) { r.Commands = [][]string{{"/bin/sh"}} },
		"other argv":  func(r *protocol.Request) { r.Cases[0].Argv[0] = "/bin/sh" },
		"traversal":   func(r *protocol.Request) { r.Cases[0].Argv[1] = "../../etc/passwd" },
		"driver":      func(r *protocol.Request) { r.Overlay = r.Snapshot },
		"environment": func(r *protocol.Request) { r.Env = map[string]string{"LD_PRELOAD": "x"} },
		"long":        func(r *protocol.Request) { r.CommandSeconds = 60 },
		"token":       func(r *protocol.Request) { r.Token = "" },
	} {
		if w := send(change); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	w := send(func(*protocol.Request) {})
	if w.Code != 200 || ran != 1 {
		t.Fatal(w.Code, w.Body)
	}
	var frames []protocol.Frame
	for dec := json.NewDecoder(w.Body); dec.More(); {
		var f protocol.Frame
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		frames = append(frames, f)
	}
	if len(frames) != 3 || frames[0].Kind != protocol.Ready || string(frames[1].Output.Stdout) != "/render views/fee.tmpl 5000" || frames[2].Summary.SourceModified {
		t.Fatal("unexpected frames")
	}
	if w := send(func(*protocol.Request) {}); w.Code != 409 || ran != 1 {
		t.Fatal("session reused", w.Code)
	}
}
