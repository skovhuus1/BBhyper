package agent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalPairingBoundToLocalHandler(t *testing.T) {
	id := "f03eb1ce-7704-42c1-a6d5-d7c80f4d3691"
	token := strings.Repeat("A", 43)
	in := LocalPairingInput{Origin: "https://192.0.2.1", Address: "192.0.2.2", Confirmed: true}
	in.Code = in.Origin + "/#bbh1." + token + "." + token
	calls := 0
	check := func(input LocalPairingInput, enabled bool, identity, auth string, want int) {
		t.Helper()
		ops := NativeOperations{}
		if enabled {
			ops.LocalPairing = func(_ context.Context, _ string, received LocalPairingInput) (LocalPairingState, error) {
				if received != input {
					t.Fatal("input changed")
				}
				calls++
				return LocalPairingState{State: "waiting"}, nil
			}
		}
		handler, err := Handler(token, id, nil, nil, nil, nil, nil, nil, nil, nil, ops)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(input)
		r := httptest.NewRequest("PUT", "/v1/local-pairing/"+id, strings.NewReader(string(b)))
		r.Header.Set("Authorization", "Bearer "+auth)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-BBHyper-Agent-ID", identity)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), token) {
			t.Fatalf("status %d, want %d and no code in response", w.Code, want)
		}
	}
	check(in, false, id, token, 404)
	check(in, true, id, "invalid", 401)
	check(in, true, "other", token, 409)
	invalid := in
	invalid.Origin = "https://another"
	check(invalid, true, id, token, 400)
	invalid = in
	invalid.Confirmed = false
	check(invalid, true, id, token, 400)
	check(in, true, id, token, 200)
	check(LocalPairingInput{}, true, id, token, 200)
	if calls != 2 {
		t.Fatalf("unexpected calls %d", calls)
	}
}
