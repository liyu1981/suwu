package lsp

import (
	"os"
)

// State is what the Code Explorer settings page shows for one catalog entry.
type State string

const (
	// StateMissing means the catalog has it for this platform and the lib dir
	// does not.
	StateMissing State = "missing"
	// StateInstalled means the stamp's version is the catalog's version.
	StateInstalled State = "installed"
	// StateUpdate means a different version is installed.
	StateUpdate State = "update"
	// StateUnsupported means the catalog has no asset for this platform. It is
	// a fact about the vendor, not an error, so the row is shown and inert.
	StateUnsupported State = "unsupported"
	// StateUnmanaged means a directory with the server's name is in the lib
	// dir but no stamp owns it: somebody put it there by hand, and the
	// installer will not touch it without force.
	StateUnmanaged State = "unmanaged"
)

// Status is one catalog entry resolved against this machine.
type Status struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Version   string   `json:"version"`
	Summary   string   `json:"summary"`
	Homepage  string   `json:"homepage"`
	License   string   `json:"license"`
	Languages []string `json:"languages"`
	Requires  []string `json:"requires,omitempty"`
	// RequiresMet is false when a display prerequisite is missing on this
	// machine. The row still offers Install (the server installs fine; it just
	// cannot serve the language until the prerequisite appears), so the UI
	// shows a hint rather than a broken button.
	RequiresMet bool `json:"requiresMet"`
	// Tools are the toolchain binaries the server's `requires` strings refer
	// to (rustc, cargo, go, zig), each resolved against this machine. Empty
	// when the server declares no recognisable prerequisites.
	Tools []ToolResolution `json:"tools,omitempty"`
	Notes string           `json:"notes,omitempty"`
	State State            `json:"state"`
	// Available is false when the catalog lists no asset for this platform.
	Available bool     `json:"available"`
	URL       string   `json:"url,omitempty"`
	Installed *Stamp   `json:"installed,omitempty"`
	Path      string   `json:"path"`
	Platforms []string `json:"platforms"`
}

// Statuses resolves every catalog entry against a platform and a data dir.
func Statuses(cat *Catalog, goos, goarch, dataDir string) ([]Status, error) {
	stamps, err := Stamps(dataDir)
	if err != nil {
		return nil, err
	}
	// A corrupt or missing store just yields no overrides; resolution falls
	// back to PATH and auto-detection.
	overrides := LoadToolOverrides(dataDir)
	out := make([]Status, 0, len(cat.Servers))
	for i := range cat.Servers {
		s := &cat.Servers[i]
		tools := resolveTools(s.Requires, overrides)
		st := Status{
			Name: s.Name, Label: s.Label, Version: s.Version, Summary: s.Summary,
			Homepage: s.Homepage, License: s.License, Languages: s.Languages,
			Requires: s.Requires, RequiresMet: toolsResolved(tools), Tools: tools,
			Notes:     s.Notes,
			Path:      ServerDir(dataDir, s.Name),
			Platforms: s.PlatformsList(),
		}
		if p, ok := s.For(goos, goarch); ok {
			st.Available = true
			st.URL = p.URL
		}
		stamp, stamped := stamps[s.Name]
		if stamped {
			cp := stamp
			st.Installed = &cp
		}
		switch {
		case !st.Available:
			st.State = StateUnsupported
		case stamped && stamp.Version == s.Version:
			st.State = StateInstalled
		case stamped:
			st.State = StateUpdate
		case dirExists(st.Path):
			st.State = StateUnmanaged
		default:
			st.State = StateMissing
		}
		out = append(out, st)
	}
	return out, nil
}

func dirExists(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.IsDir()
}
