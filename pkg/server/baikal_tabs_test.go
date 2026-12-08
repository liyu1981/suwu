package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stripJSON(t *testing.T, spaces map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"spaces": spaces})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A strip is rebuilt from the parsed JSON, which is what drops fields the tile
// does not send and enforces the caps.
func TestValidateBaikalStrip(t *testing.T) {
	valid := map[string]any{
		"s1": map[string]any{
			"tabs": []map[string]any{
				{"id": "t1", "terminal": "t1", "title": "suwu-dev"},
				{"id": "t2", "terminal": "t2", "title": "claude", "observe": true},
			},
			"activeId": "t2",
		},
	}
	strips, err := validateBaikalStrip(stripJSON(t, valid))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if len(strips) != 1 || len(strips["s1"].Tabs) != 2 {
		t.Fatalf("strips = %+v", strips)
	}
	if strips["s1"].ActiveID != "t2" {
		t.Errorf("activeId = %q, want t2", strips["s1"].ActiveID)
	}
	if !strips["s1"].Tabs[1].Observe {
		t.Error("observe flag was dropped")
	}

	// An activeId that names no tab is cleared rather than left dangling.
	dangling := map[string]any{"s1": map[string]any{
		"tabs":     []map[string]any{{"id": "t1", "terminal": "t1"}},
		"activeId": "gone",
	}}
	out, err := validateBaikalStrip(stripJSON(t, dangling))
	if err != nil {
		t.Fatal(err)
	}
	if out["s1"].ActiveID != "" {
		t.Errorf("dangling activeId = %q, want cleared", out["s1"].ActiveID)
	}

	cases := []struct {
		name string
		body map[string]any
	}{
		{"unknown space id", map[string]any{"../etc": map[string]any{"tabs": []any{}}}},
		{"unknown terminal", map[string]any{"s1": map[string]any{
			"tabs": []map[string]any{{"id": "t1", "terminal": "x;rm -rf /"}},
		}}},
		{"missing terminal", map[string]any{"s1": map[string]any{
			"tabs": []map[string]any{{"id": "t1"}},
		}}},
		{"empty tab id", map[string]any{"s1": map[string]any{
			"tabs": []map[string]any{{"id": "", "terminal": "t1"}},
		}}},
	}
	for _, tc := range cases {
		if _, err := validateBaikalStrip(stripJSON(t, tc.body)); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}

	tooMany := make([]map[string]any, 0, baikalTabsMaxTabs+1)
	for i := 0; i <= baikalTabsMaxTabs; i++ {
		tooMany = append(tooMany, map[string]any{
			"id": fmt.Sprintf("t%d", i), "terminal": fmt.Sprintf("t%d", i),
		})
	}
	bigTabs := map[string]any{"s1": map[string]any{"tabs": tooMany}}
	if _, err := validateBaikalStrip(stripJSON(t, bigTabs)); err == nil ||
		!strings.Contains(err.Error(), "too large") {
		t.Errorf("too many tabs: err = %v, want too large", err)
	}
}

// One core session's strip is another's: tabs from ?session=foo name terminals
// that do not exist in the default session.
func TestBaikalTabsStoreSessionIsolation(t *testing.T) {
	dir := t.TempDir()
	store := newBaikalTabsStore(dir)
	defaultStrip := map[string]baikalSpaceTabs{
		"s1": {Tabs: []baikalTab{{ID: "t1", Terminal: "t1", Title: "a"}}},
	}
	if err := store.put("default", defaultStrip); err != nil {
		t.Fatal(err)
	}
	if got, exists := store.get("default"); !exists || len(got["s1"].Tabs) != 1 {
		t.Errorf("default: %v exists=%v", got, exists)
	}
	if got, exists := store.get("foo"); exists || len(got) != 0 {
		t.Errorf("foo: %v exists=%v, want an empty, never-written session", got, exists)
	}

	// A fresh store (a server restart) reads the same file back.
	reopened := newBaikalTabsStore(dir)
	got, exists := reopened.get("default")
	if !exists || len(got["s1"].Tabs) != 1 || got["s1"].Tabs[0].Terminal != "t1" {
		t.Fatalf("after reopen: %v exists=%v", got, exists)
	}
	// …and a corrupt file is an empty store, not a crash.
	if err := os.WriteFile(filepath.Join(dir, "baikal-tabs.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := newBaikalTabsStore(dir)
	if got, exists := broken.get("default"); exists || len(got) != 0 {
		t.Errorf("corrupt file: %v exists=%v", got, exists)
	}
}

// No data directory (tests, embedders) keeps the state in memory.
func TestBaikalTabsStoreWithoutDataDir(t *testing.T) {
	store := newBaikalTabsStore("")
	if err := store.put("default", map[string]baikalSpaceTabs{
		"s1": {Tabs: []baikalTab{{ID: "t1", Terminal: "t1"}}},
	}); err != nil {
		t.Fatalf("put with no data dir: %v", err)
	}
	got, exists := store.get("default")
	if !exists || len(got["s1"].Tabs) != 1 {
		t.Errorf("got %v exists=%v", got, exists)
	}
}

func TestBaikalTabsEndpoint(t *testing.T) {
	ts := baikalServer(t)

	t.Run("requires auth", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/baikal/tabs", nil)
		req.Host = "127.0.0.1"
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 401/403", resp.StatusCode)
		}
	})

	t.Run("empty until written", func(t *testing.T) {
		body := getJSON(t, ts, "/api/baikal/tabs?token=testtoken")
		if body["exists"] != false {
			t.Errorf("exists = %v, want false", body["exists"])
		}
	})

	t.Run("round trip", func(t *testing.T) {
		strip := map[string]any{
			"s1": map[string]any{
				"tabs": []map[string]any{
					{"id": "t1", "terminal": "t1", "title": "shell"},
				},
				"activeId": "t1",
			},
		}
		req, _ := http.NewRequest(
			http.MethodPost,
			ts.URL+"/api/baikal/tabs?token=testtoken",
			bytes.NewReader(stripJSON(t, strip)),
		)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("post status = %d", resp.StatusCode)
		}

		body := getJSON(t, ts, "/api/baikal/tabs?token=testtoken")
		if body["exists"] != true {
			t.Errorf("exists = %v, want true", body["exists"])
		}
		spaces, ok := body["spaces"].(map[string]any)
		if !ok {
			t.Fatalf("spaces = %T", body["spaces"])
		}
		entry, ok := spaces["s1"].(map[string]any)
		if !ok || entry["activeId"] != "t1" {
			t.Errorf("spaces = %v", body["spaces"])
		}
	})

	t.Run("rejects a malformed strip", func(t *testing.T) {
		req, _ := http.NewRequest(
			http.MethodPost,
			ts.URL+"/api/baikal/tabs?token=testtoken",
			strings.NewReader(`{"spaces":{"../etc":{"tabs":[]}}}`),
		)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("rejects an oversized body", func(t *testing.T) {
		huge := make([]byte, baikalTabsMaxBytes+1024)
		for i := range huge {
			huge[i] = ' '
		}
		body := append([]byte(`{"spaces":`), huge...)
		body = append(body, `}`...)
		req, _ := http.NewRequest(
			http.MethodPost,
			ts.URL+"/api/baikal/tabs?token=testtoken",
			bytes.NewReader(body),
		)
		req.Host = "127.0.0.1"
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func getJSON(t *testing.T, ts *httptest.Server, path string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	req.Host = "127.0.0.1"
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}
