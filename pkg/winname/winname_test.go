package winname

import (
	"runtime"
	"testing"
)

func TestReservedBase(t *testing.T) {
	reserved := []string{
		"CON", "con", "Con.txt", "con.log",
		"NUL", "nul", "nul.txt",
		"PRN", "AUX",
		"COM1", "com5.log", "COM9",
		"LPT1", "lpt9.tar.gz",
		"dir/CON", "dir\\nul.txt",
	}
	for _, name := range reserved {
		if !ReservedBase(name) {
			t.Errorf("ReservedBase(%q) = false, want true", name)
		}
	}
	notReserved := []string{
		"", "notes.txt", "console", "null", "com10", "lpt0",
		"dummy", ".git", "data.tar.gz", "my file.txt", "con soles",
		"a/b/c.log",
	}
	for _, name := range notReserved {
		if ReservedBase(name) {
			t.Errorf("ReservedBase(%q) = true, want false", name)
		}
	}
}

func TestGuardName(t *testing.T) {
	bad := []string{
		"CON", "con.txt", "dir/con.log", "dir\\nul", "a/b/COM1/x",
		"foo.", "foo ", "foo. ", "trailing/dir/ ",
	}
	for _, name := range bad {
		if err := guardName(name); err == nil {
			t.Errorf("guardName(%q) = nil, want error", name)
		}
	}
	ok := []string{
		"normal.txt", "a/b/c.log", "my file.txt", "file.tar.gz",
		"no-extension", "a.b.c.d",
	}
	for _, name := range ok {
		if err := guardName(name); err != nil {
			t.Errorf("guardName(%q) = %v, want nil", name, err)
		}
	}
}

func TestGuardNoopOnNonWindows(t *testing.T) {
	// Guard short-circuits on non-Windows hosts; the rules themselves are
	// covered by TestGuardName, which calls guardName directly.
	if err := Guard("CON"); err != nil && runtime.GOOS != "windows" {
		t.Errorf("Guard(%q) on %s returned %v, want nil on non-Windows", "CON", runtime.GOOS, err)
	}
}
