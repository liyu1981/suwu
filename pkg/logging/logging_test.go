package logging

import "testing"

func TestDevEnabled(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"true", true},
		{"false", false},
		{"TRUE", false}, // the rest of the code base compares exactly "true"
		{"1", false},
		{"", false},
	} {
		t.Setenv("SUWU_DEV", tc.value)
		if got := DevEnabled(); got != tc.want {
			t.Errorf("DevEnabled with SUWU_DEV=%q = %v, want %v", tc.value, got, tc.want)
		}
	}
}
