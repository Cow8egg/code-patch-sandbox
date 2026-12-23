package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"example.org/code-patch-sandbox/internal/shipping"
)

func TestSingleUseSession(t *testing.T) {
	handler := session()
	for _, tc := range []struct {
		patch string
		want  int
	}{{shipping.Stuck, 400}, {shipping.Fix, 200}, {shipping.Fix, 409}} {
		data, _ := json.Marshal(shipping.Request{Phase: "evaluate", Source: shipping.Original, Patch: tc.patch, Inputs: []int{5000}})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("POST", "/observe", bytes.NewReader(data)))
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
		if w.Code == 200 {
			var reply shipping.Reply
			if json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Hash != shipping.Digest(shipping.Fix) || len(reply.Values) != 1 || reply.Values[0] != "FREE" {
				t.Fatal("unexpected response")
			}
		}
	}
}
