package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeToolpath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	good := filepath.Join(home, "bin", "go")
	fakeExec(t, good)

	got, err := NormalizeToolpath(ToolGo, good)
	if err != nil || got != good {
		t.Errorf("NormalizeToolpath(good) = %q, %v", got, err)
	}
	// ~ expands to the home dir.
	tilde := filepath.Join("~", "bin", "go")
	got, err = NormalizeToolpath(ToolGo, tilde)
	if err != nil || got != good {
		t.Errorf("NormalizeToolpath(~…) = %q, %v, want %q", got, err, good)
	}

	for _, bad := range []struct{ key, value, why string }{
		{ToolGo, "", "empty"},
		{ToolGo, "relative/go", "relative path"},
		{ToolGo, filepath.Join(home, "nowhere"), "missing file"},
		{ToolGo, home, "directory"},
		{"javac", good, "unknown tool"},
	} {
		if _, err := NormalizeToolpath(bad.key, bad.value); err == nil {
			t.Errorf("NormalizeToolpath(%q, %q) accepted %s", bad.key, bad.value, bad.why)
		}
	}

	// A non-executable file is rejected.
	plain := filepath.Join(home, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeToolpath(ToolGo, plain); err == nil {
		t.Error("non-executable file accepted")
	}
}

func TestToolpathsStoreRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	good := filepath.Join(t.TempDir(), "go")
	fakeExec(t, good)

	saved, err := SaveToolOverrides(dataDir, map[string]string{ToolGo: good})
	if err != nil {
		t.Fatal(err)
	}
	if saved[ToolGo] != good {
		t.Fatalf("saved = %v", saved)
	}
	loaded := LoadToolOverrides(dataDir)
	if loaded[ToolGo] != good || len(loaded) != 1 {
		t.Errorf("loaded = %v", loaded)
	}

	// An empty map clears the store but keeps the file valid.
	if _, err := SaveToolOverrides(dataDir, nil); err != nil {
		t.Fatal(err)
	}
	if loaded := LoadToolOverrides(dataDir); len(loaded) != 0 {
		t.Errorf("after clear, loaded = %v", loaded)
	}
}

func TestToolpathsStoreInvalidLeavesFileAlone(t *testing.T) {
	dataDir := t.TempDir()
	good := filepath.Join(t.TempDir(), "go")
	fakeExec(t, good)
	if _, err := SaveToolOverrides(dataDir, map[string]string{ToolGo: good}); err != nil {
		t.Fatal(err)
	}

	// One bad entry fails the whole save; the previous store must survive.
	_, err := SaveToolOverrides(dataDir, map[string]string{
		ToolGo:  good,
		ToolZig: filepath.Join(t.TempDir(), "nowhere"),
	})
	if err == nil {
		t.Fatal("invalid save accepted")
	}
	loaded := LoadToolOverrides(dataDir)
	if loaded[ToolGo] != good || len(loaded) != 1 {
		t.Errorf("store changed after failed save: %v", loaded)
	}
	// No temp litter behind: only the store file itself.
	entries, _ := os.ReadDir(dataDir)
	if len(entries) != 1 || entries[0].Name() != "lsp-toolpaths.json" {
		t.Errorf("unexpected files in data dir after failed save")
	}
}

func TestToolpathsStoreCorruptIsIgnored(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(toolpathsFile(dataDir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if loaded := LoadToolOverrides(dataDir); loaded != nil {
		t.Errorf("corrupt store should load as nil, got %v", loaded)
	}
	// Missing file is nil too, silently.
	empty := t.TempDir()
	if loaded := LoadToolOverrides(empty); loaded != nil {
		t.Errorf("missing store should load as nil, got %v", loaded)
	}
}
