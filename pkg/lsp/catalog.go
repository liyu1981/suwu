// Package lsp installs and describes the language servers the Code Explorer
// runs. The catalog lives in lsp/catalog.json (embedded, like the tools
// catalog) and is deliberately separate from tools/catalog.json: language
// servers are not tools. They install under <dataDir>/lib/lsp/<name>/, never
// onto PATH, and Suwu launches them by their recorded path
// (docs/code_explorer_lsp_support_plan.md §4a).
package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	catalog "suwu/lsp"
)

// SchemaVersion is the catalog schema this build understands.
const SchemaVersion = 1

// Archive kinds a platform entry may declare. "gz" is a bare gzip-compressed
// executable (rust-analyzer ships those), unpacked to the server's bin file.
const (
	ArchiveTarGz = "tar.gz"
	ArchiveTarXz = "tar.xz"
	ArchiveZip   = "zip"
	ArchiveGz    = "gz"
)

// MaxArchiveBytes bounds a downloaded archive, same budget as the tools
// installer.
const MaxArchiveBytes = 128 << 20

// Catalog is lsp/catalog.json.
type Catalog struct {
	Schema    int      `json:"schema"`
	UpdatedAt string   `json:"updatedAt"`
	Servers   []Server `json:"servers"`
}

// Server is one installable language server.
type Server struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Version   string   `json:"version"`
	Summary   string   `json:"summary"`
	Homepage  string   `json:"homepage"`
	License   string   `json:"license"`
	Languages []string `json:"languages"`
	// Requires is display-only: a prerequisite the user must provide (a Go SDK,
	// a Zig toolchain), never something this installer fetches.
	Requires []string `json:"requires,omitempty"`
	Notes    string   `json:"notes,omitempty"`
	// RootMarkers locate a workspace for this language.
	RootMarkers []string `json:"rootMarkers,omitempty"`
	// Bin is the server executable, relative to the install directory.
	Bin string `json:"bin"`
	// Args are prepended after the binary when launching (ty needs "server",
	// tsrs needs "--lsp -stdio").
	Args      []string            `json:"args,omitempty"`
	Platforms map[string]Platform `json:"platforms"`
}

// Platform is one platform's pinned download.
type Platform struct {
	// Archive is ArchiveTarGz, ArchiveTarXz, ArchiveZip or ArchiveGz.
	Archive string `json:"archive"`
	// URL must be https: a plain-http download would make the pin moot.
	URL string `json:"url"`
	// SHA256 is the archive's digest, lower-case hex.
	SHA256 string `json:"sha256"`
	// Strip is how many leading path components to drop from archive member
	// names before writing them (release tarballs usually wrap everything in
	// one directory; npm tarballs wrap in "package/").
	Strip int `json:"strip"`
}

var (
	nameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	platformRe = regexp.MustCompile(`^(linux|darwin|windows)-(amd64|arm64)$`)
	shaRe      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Parse decodes and validates a catalog. The whole document is rejected on the
// first problem, mirroring the tools catalog: a server that cannot trust one
// row cannot trust the list.
func Parse(data []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse lsp catalog: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate checks every rule the installer relies on.
func (c *Catalog) Validate() error {
	if c.Schema != SchemaVersion {
		return fmt.Errorf("lsp catalog schema %d is not supported (want %d)", c.Schema, SchemaVersion)
	}
	if len(c.Servers) == 0 {
		return errors.New("lsp catalog lists no servers")
	}
	seen := make(map[string]bool, len(c.Servers))
	for i := range c.Servers {
		s := &c.Servers[i]
		if err := s.validate(); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("server %q is listed twice", s.Name)
		}
		seen[s.Name] = true
	}
	return nil
}

func (s *Server) validate() error {
	if !nameRe.MatchString(s.Name) {
		return fmt.Errorf("server name %q must be lowercase letters, digits, '-' or '_'", s.Name)
	}
	if strings.TrimSpace(s.Version) == "" {
		return fmt.Errorf("server %q has no version", s.Name)
	}
	if strings.TrimSpace(s.Bin) == "" {
		return fmt.Errorf("server %q has no bin", s.Name)
	}
	if len(s.Languages) == 0 {
		return fmt.Errorf("server %q serves no languages", s.Name)
	}
	if len(s.Platforms) == 0 {
		return fmt.Errorf("server %q lists no platforms", s.Name)
	}
	for key, p := range s.Platforms {
		if !platformRe.MatchString(key) {
			return fmt.Errorf("server %q: platform %q must be <linux|darwin|windows>-<amd64|arm64>", s.Name, key)
		}
		if !strings.HasPrefix(p.URL, "https://") {
			return fmt.Errorf("server %q (%s): url must be https", s.Name, key)
		}
		if !shaRe.MatchString(p.SHA256) {
			return fmt.Errorf("server %q (%s): sha256 must be 64 lower-case hex characters", s.Name, key)
		}
		if p.Strip < 0 {
			return fmt.Errorf("server %q (%s): strip cannot be negative", s.Name, key)
		}
		switch p.Archive {
		case ArchiveTarGz, ArchiveTarXz, ArchiveZip, ArchiveGz:
		default:
			return fmt.Errorf("server %q (%s): unknown archive kind %q", s.Name, key, p.Archive)
		}
	}
	return nil
}

// Find returns the server with this name.
func (c *Catalog) Find(name string) (*Server, bool) {
	for i := range c.Servers {
		if c.Servers[i].Name == name {
			return &c.Servers[i], true
		}
	}
	return nil, false
}

// FindForLanguage returns the first server that claims the language.
func (c *Catalog) FindForLanguage(lang string) (*Server, bool) {
	for i := range c.Servers {
		for _, l := range c.Servers[i].Languages {
			if l == lang {
				return &c.Servers[i], true
			}
		}
	}
	return nil, false
}

// For returns the catalog platform entry for a target, if any.
func (s *Server) For(goos, goarch string) (Platform, bool) {
	p, ok := s.Platforms[PlatformKey(goos, goarch)]
	return p, ok
}

// PlatformKey is the catalog's platform spelling.
func PlatformKey(goos, goarch string) string { return goos + "-" + goarch }

// PlatformsList returns the sorted platform keys, for the settings page.
func (s *Server) PlatformsList() []string {
	out := make([]string, 0, len(s.Platforms))
	for k := range s.Platforms {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

var (
	builtinOnce sync.Once
	builtinCat  *Catalog
	builtinErr  error
)

// Builtin parses the catalog embedded in this build, cached like the tools
// catalog's.
func Builtin() (*Catalog, error) {
	builtinOnce.Do(func() {
		builtinCat, builtinErr = Parse(catalog.Builtin)
	})
	return builtinCat, builtinErr
}
