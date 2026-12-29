package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestRoomCredentialsAndRepeatableDelivery(t *testing.T) {
	r := room{
		path: filepath.Join(t.TempDir(), "room.json"),
		data: roomState{
			People: map[string]string{digest("alice-key"): "Alice", digest("bob-key"): "Bob"},
			Bots:   map[string]string{digest("cedar-key"): "cedar", digest("maple-key"): "maple"},
		},
	}
	handler := r.handler()
	call := func(method, path, key, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+key)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, resp.Code, status, resp.Body)
		}
		return resp.Body.Bytes()
	}

	call("GET", "/api/room", "cedar-key", "", 401)
	call("GET", "/api/bot/job", "alice-key", "", 401)
	const payload = `{"id":"send-1","text":"Hello","bot":"cedar"}`
	first := call("POST", "/api/messages", "alice-key", payload, 200)
	if again := call("POST", "/api/messages", "alice-key", payload, 200); !bytes.Equal(first, again) {
		t.Fatal("retry changed the saved message")
	}
	if result := call("GET", "/api/bot/job", "maple-key", "", 200); string(result) != "null\n" {
		t.Fatal("maple received cedar's work")
	}
	var pending job
	if err := json.Unmarshal(call("GET", "/api/bot/job", "cedar-key", "", 200), &pending); err != nil {
		t.Fatal(err)
	}
	end := "/api/bot/job/" + pending.ID
	call("POST", end, "maple-key", `{"text":"wrong bot"}`, 404)
	call("POST", end, "cedar-key", `{"text":"Hello from Cedar"}`, 204)
	call("POST", end, "cedar-key", `{"text":"Hello from Cedar"}`, 204)
	var state roomState
	if err := loadJSON(r.path, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Messages) != 2 || state.Messages[1].Author != "cedar" || !state.Jobs[0].Done {
		t.Fatalf("unexpected persisted state: %+v", state)
	}
	call("GET", "/api/room", "bob-key", "", http.StatusOK)
}
