// Package winname guards filenames against Windows filesystem semantics
// that the rest of the codebase assumes POSIX about: reserved device
// names (CON, NUL, COM1…) and trailing dots or spaces. Upload and
// install paths run names through Guard.
//
// Guard is a no-op on non-Windows hosts: these are Windows filesystem
// restrictions, not general path hygiene, and a Linux host can
// legitimately hold a file named "con".
package winname

import (
	"fmt"
	"runtime"
	"strings"
)

// reserved is the set of Windows device base names (case-insensitive).
// Extensions are ignored: "con.txt" refers to the same device as "con".
var reserved = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// ReservedBase reports whether name is a reserved Windows device name.
// The comparison is case-insensitive and the extension is ignored.
func ReservedBase(name string) bool {
	// Base name after the last separator (both kinds: callers pass
	// slash- or backslash-separated paths).
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	b := strings.ToLower(name)
	if i := strings.IndexByte(b, '.'); i >= 0 {
		b = b[:i]
	}
	return reserved[b]
}

// Guard returns an error if name — a filename or a slash- or
// backslash-separated path — could not be created on a Windows
// filesystem: a reserved device base name in any segment, or a segment
// ending in a dot or space. On non-Windows hosts it always returns nil.
func Guard(name string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	return guardName(name)
}

// guardName is the platform-independent check; tests exercise it on every
// host so the rules stay verified even where Guard short-circuits.
func guardName(name string) error {
	for _, seg := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
		switch {
		case ReservedBase(seg):
			return fmt.Errorf("%q is a reserved Windows device name", seg)
		case seg != strings.TrimRight(seg, " ."):
			return fmt.Errorf("%q ends in a dot or space, which Windows strips", seg)
		}
	}
	return nil
}
