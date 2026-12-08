package server

// Baikal's tab pills, synced between devices.
//
// Every other tile keeps its session state in the browser's localStorage, which
// is per browser: the phone and the laptop each had their own copy of which
// terminals were open, so a pill opened on one never showed on the other. The
// Baikal strip is different in kind — the pills name terminals that live in a
// herdr-core on the *server*, so every browser is looking at the same list and
// there is no reason for each to keep its own copy of it.
//
// So the strip's `spaces` (space id -> tabs + active tab) is stored server-side
// and shared, while `activeSpaceId` and `todoSpaces` stay local: which space
// you are looking at, and whether its TODO strip is open, are per-device
// choices. Last writer wins; there is no merge, because the state is small and
// a merge would invent tabs nobody opened.
//
// Storage is one JSON file under the data directory, written atomically, and
// keyed by core session — tabs from `?session=foo` are terminals that do not
// exist in the default session, so they must not be shown there.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// What a strip must not be.
var (
	errBaikalTabsInvalid = errors.New("invalid tab strip")
	errBaikalTabsTooBig  = errors.New("tab strip is too large")
)

// baikalTab is one pill, in the shape the tile already uses for `BaikalTab`.
type baikalTab struct {
	ID       string `json:"id"`
	Terminal string `json:"terminal"`
	Title    string `json:"title"`
	Observe  bool   `json:"observe,omitempty"`
}

// baikalSpaceTabs is one space's strip: its pills and which one is selected.
type baikalSpaceTabs struct {
	Tabs     []baikalTab `json:"tabs"`
	ActiveID string      `json:"activeId"`
}

// Caps so a hostile (or merely broken) client cannot write an unbounded file.
const (
	baikalTabsMaxBytes  = 1 << 20 // 1 MiB
	baikalTabsMaxSpaces = 500
	baikalTabsMaxTabs   = 200
	baikalTabsMaxTitle  = 512
)

// baikalTabsFile is the on-disk shape: core session -> space id -> strip.
type baikalTabsFile struct {
	Sessions map[string]map[string]baikalSpaceTabs `json:"sessions"`
}

// baikalTabsStore keeps the strips in memory and mirrors them to disk. Reads
// are lazy so a server that never opens Baikal never touches the file.
type baikalTabsStore struct {
	mu       sync.Mutex
	dataDir  string
	sessions map[string]map[string]baikalSpaceTabs
	loaded   bool
}

func newBaikalTabsStore(dataDir string) *baikalTabsStore {
	return &baikalTabsStore{dataDir: dataDir, sessions: map[string]map[string]baikalSpaceTabs{}}
}

func (s *baikalTabsStore) path() string {
	if s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "baikal-tabs.json")
}

// load reads the file once. A missing or corrupt file is an empty store: a
// broken sync must not stop the tile from working with whatever it has.
func (s *baikalTabsStore) load() {
	if s.loaded {
		return
	}
	s.loaded = true
	path := s.path()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var file baikalTabsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return
	}
	if file.Sessions != nil {
		s.sessions = file.Sessions
	}
}

// save persists the whole store. dataDir == "" (tests, embedders) keeps the
// state in memory only.
func (s *baikalTabsStore) save() error {
	path := s.path()
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(baikalTabsFile{Sessions: s.sessions})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".baikal-tabs.*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// get returns one session's strips. `exists` reports whether this session has
// ever been written, which is what lets a first run tell "nothing stored yet"
// from "stored and empty" — the difference decides whether the tile seeds the
// server from its own localStorage instead of showing an empty strip.
func (s *baikalTabsStore) get(session string) (map[string]baikalSpaceTabs, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	strips, ok := s.sessions[session]
	if !ok {
		return map[string]baikalSpaceTabs{}, false
	}
	return strips, true
}

// put replaces one session's strips.
func (s *baikalTabsStore) put(session string, strips map[string]baikalSpaceTabs) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load()
	if strips == nil {
		strips = map[string]baikalSpaceTabs{}
	}
	s.sessions[session] = strips
	return s.save()
}

// validateBaikalStrip rebuilds the strips from the parsed JSON, which drops any
// field the tile does not send, and enforces the caps. It returns nil (and an
// error) for anything that does not look like a strip.
func validateBaikalStrip(raw []byte) (map[string]baikalSpaceTabs, error) {
	var payload struct {
		Spaces map[string]*struct {
			Tabs []struct {
				ID       string `json:"id"`
				Terminal string `json:"terminal"`
				Title    string `json:"title"`
				Observe  bool   `json:"observe"`
			} `json:"tabs"`
			ActiveID string `json:"activeId"`
		} `json:"spaces"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Spaces == nil {
		return map[string]baikalSpaceTabs{}, nil
	}
	if len(payload.Spaces) > baikalTabsMaxSpaces {
		return nil, errBaikalTabsTooBig
	}
	out := make(map[string]baikalSpaceTabs, len(payload.Spaces))
	for spaceID, entry := range payload.Spaces {
		if entry == nil {
			continue
		}
		if !baikalTerminalRE.MatchString(spaceID) {
			return nil, errBaikalTabsInvalid
		}
		if len(entry.Tabs) > baikalTabsMaxTabs {
			return nil, errBaikalTabsTooBig
		}
		tabs := make([]baikalTab, 0, len(entry.Tabs))
		for _, tab := range entry.Tabs {
			if tab.ID == "" || len(tab.ID) > 128 || !baikalTerminalRE.MatchString(tab.Terminal) {
				return nil, errBaikalTabsInvalid
			}
			title := tab.Title
			if len(title) > baikalTabsMaxTitle {
				title = title[:baikalTabsMaxTitle]
			}
			tabs = append(tabs, baikalTab{
				ID:       tab.ID,
				Terminal: tab.Terminal,
				Title:    title,
				Observe:  tab.Observe,
			})
		}
		active := entry.ActiveID
		if active != "" {
			found := false
			for _, tab := range tabs {
				if tab.ID == active {
					found = true
					break
				}
			}
			if !found {
				active = ""
			}
		}
		out[spaceID] = baikalSpaceTabs{Tabs: tabs, ActiveID: active}
	}
	return out, nil
}

// handleBaikalTabs answers GET (read one session's strips) and POST (replace
// one session's strips). Both sit behind the same session auth as the rest of
// /api/baikal/*.
func (s *Server) handleBaikalTabs(w http.ResponseWriter, r *http.Request) {
	if s.validateRequest(w, r) == "" {
		return
	}
	switch r.Method {
	case http.MethodGet:
		session := baikalSession(r)
		strips, exists := s.baikalTabs.get(session)
		writeJSON(w, http.StatusOK, map[string]any{"spaces": strips, "exists": exists})
	case http.MethodPost:
		session := baikalSession(r)
		r.Body = http.MaxBytesReader(w, r.Body, baikalTabsMaxBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
		strips, err := validateBaikalStrip(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.baikalTabs.put(session, strips); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		w.Header().Set("Allow", "GET, POST")
		writePlain(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}
