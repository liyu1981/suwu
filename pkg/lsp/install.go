package lsp

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ulikunitz/xz"

	"suwu/pkg/bindir"
)

// StampSchema is the stamp format this build writes and reads.
const StampSchema = 1

// ErrNoStamp means the server is not installed by Suwu (a directory may still
// be there that somebody else put).
var ErrNoStamp = errors.New("no stamp: not installed by suwu lsp")

// Stamp records one complete install. It is written last, so its presence
// always means the install directory is in place.
type Stamp struct {
	Schema      int    `json:"schema"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	GOOS        string `json:"goos"`
	GOARCH      string `json:"goarch"`
	InstalledAt string `json:"installedAt"`
	Source      string `json:"source,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	// Bin is the server executable relative to the install directory, copied
	// from the catalog so the launcher never has to re-read it.
	Bin string `json:"bin"`
}

// Options controls one install.
type Options struct {
	// DataDir is the Suwu data directory; servers live in <dataDir>/lib/lsp.
	DataDir string
	// Force replaces an existing install even when it is the same version.
	Force bool
	// Client is the HTTP transport; nil means a client with a 5-minute budget.
	Client *http.Client
	// Progress, when set, receives the download counters.
	Progress func(name string, done, total int64)
	// LockHeld says the caller already holds bindir.Lock for this data dir.
	LockHeld bool
}

// Result reports what an install did.
type Result struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Skipped  bool   `json:"skipped"`
	Replaced bool   `json:"replaced"`
	Dir      string `json:"dir"`
}

// LibDir is where language servers install: <dataDir>/lib/lsp. Nothing here
// goes on PATH (docs/code_explorer_lsp_support_plan.md §4a).
func LibDir(dataDir string) string { return filepath.Join(dataDir, "lib", "lsp") }

// ServerDir is one server's install directory.
func ServerDir(dataDir, name string) string { return filepath.Join(LibDir(dataDir), name) }

// stampDir holds one <name>.json per installed server. Dot-prefixed so it can
// never be mistaken for a server directory.
func stampDir(dataDir string) string { return filepath.Join(LibDir(dataDir), ".stamps") }

func stampPath(dataDir, name string) string {
	return filepath.Join(stampDir(dataDir), name+".json")
}

// ReadStamp returns one server's stamp.
func ReadStamp(dataDir, name string) (Stamp, error) {
	data, err := os.ReadFile(stampPath(dataDir, name))
	if err != nil {
		if os.IsNotExist(err) {
			return Stamp{}, ErrNoStamp
		}
		return Stamp{}, err
	}
	var s Stamp
	if err := json.Unmarshal(data, &s); err != nil {
		return Stamp{}, fmt.Errorf("read stamp for %s: %w", name, err)
	}
	return s, nil
}

// Stamps returns every stamp, keyed by server name. A malformed stamp is
// reported in the map's error instead of hiding the rest.
func Stamps(dataDir string) (map[string]Stamp, error) {
	entries, err := os.ReadDir(stampDir(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]Stamp{}, nil
		}
		return nil, err
	}
	out := make(map[string]Stamp, len(entries))
	var firstErr error
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		s, err := ReadStamp(dataDir, name)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out[name] = s
	}
	return out, firstErr
}

// Install downloads, verifies and installs one catalog server. The whole
// archive is unpacked (not a declared subset) because servers ship data beside
// the binary: tsrs needs its default .d.ts libraries, zls its builtins.
func Install(ctx context.Context, srv *Server, p Platform, opt Options) (Result, error) {
	res := Result{Name: srv.Name, Version: srv.Version}
	if err := validateTarget(srv, opt.DataDir); err != nil {
		return res, err
	}
	if err := validateURL(srv.Name, p.URL); err != nil {
		return res, err
	}
	if !opt.LockHeld {
		unlock, err := bindir.Lock(opt.DataDir)
		if err != nil {
			return res, err
		}
		defer unlock()
	}
	libDir := LibDir(opt.DataDir)
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		return res, fmt.Errorf("create %s: %w", libDir, err)
	}

	// A stamp is proof we put this directory there, so both an upgrade of our
	// own install and taking over a hand-made one replace it. Only a directory
	// no stamp claims needs --force.
	allowReplace := opt.Force
	if existing, err := ReadStamp(opt.DataDir, srv.Name); err == nil {
		allowReplace = true
		if existing.Version == srv.Version && !opt.Force {
			res.Skipped = true
			res.Dir = ServerDir(opt.DataDir, srv.Name)
			return res, nil
		}
	}
	target := ServerDir(opt.DataDir, srv.Name)
	if _, err := os.Lstat(target); err == nil && !allowReplace {
		return res, fmt.Errorf("%s already exists in %s; pass force to replace it", srv.Name, libDir)
	}

	stageRoot := filepath.Join(libDir, ".stage")
	if err := os.MkdirAll(stageRoot, 0o755); err != nil {
		return res, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.Remove(stageRoot) }()
	stage, err := os.MkdirTemp(stageRoot, srv.Name+"-")
	if err != nil {
		return res, fmt.Errorf("create staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()

	archive, err := download(ctx, srv, p, opt)
	if err != nil {
		return res, err
	}
	defer func() { _ = os.Remove(archive) }()

	if err := extract(p, archive, stage, srv.Bin); err != nil {
		return res, err
	}
	binPath := filepath.Join(stage, filepath.FromSlash(srv.Bin))
	info, err := os.Lstat(binPath)
	if err != nil && runtime.GOOS == "windows" {
		// Windows executables carry .exe; the catalog's bin field stays
		// extensionless because the same value names the binary on every
		// platform (the Windows zips ship rust-analyzer.exe and friends,
		// the npm packages ship tsrs.exe).
		candidate := binPath + ".exe"
		if info2, err2 := os.Lstat(candidate); err2 == nil {
			binPath, info, err = candidate, info2, nil
		}
	}
	if err != nil {
		return res, fmt.Errorf("install %s: %s missing from the payload", srv.Name, srv.Bin)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return res, fmt.Errorf("install %s: %s is not a regular file", srv.Name, srv.Bin)
	}
	if err := os.Chmod(binPath, 0o755); err != nil {
		return res, err
	}

	if allowReplace {
		if _, err := os.Lstat(target); err == nil {
			old := target + ".old"
			_ = os.RemoveAll(old)
			if err := os.Rename(target, old); err != nil {
				return res, fmt.Errorf("set aside %s: %w", target, err)
			}
			defer func() { _ = os.RemoveAll(old) }()
			res.Replaced = true
		}
	}
	if err := os.Rename(stage, target); err != nil {
		return res, fmt.Errorf("install %s: %w", srv.Name, err)
	}

	stamp := Stamp{
		Schema:      StampSchema,
		Name:        srv.Name,
		Version:     srv.Version,
		GOOS:        runtime.GOOS,
		GOARCH:      runtime.GOARCH,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
		Source:      p.URL,
		SHA256:      p.SHA256,
		Bin:         srv.Bin,
	}
	if err := writeStamp(opt.DataDir, stamp); err != nil {
		return res, err
	}
	res.Dir = target
	return res, nil
}

// Uninstall removes exactly what a stamp owns: the install directory and the
// stamp.
func Uninstall(opt Options, name string) (Result, error) {
	res := Result{Name: name}
	if opt.DataDir == "" {
		return res, errors.New("data directory is required")
	}
	if !opt.LockHeld {
		unlock, err := bindir.Lock(opt.DataDir)
		if err != nil {
			return res, err
		}
		defer unlock()
	}
	stamp, err := ReadStamp(opt.DataDir, name)
	if err != nil {
		if errors.Is(err, ErrNoStamp) {
			return res, fmt.Errorf("%s is not installed by suwu lsp (remove the directory yourself if it is there)", name)
		}
		return res, err
	}
	res.Version = stamp.Version
	target := ServerDir(opt.DataDir, name)
	if err := bindir.Within(LibDir(opt.DataDir), target); err != nil {
		return res, err
	}
	if err := os.RemoveAll(target); err != nil {
		return res, err
	}
	if err := os.Remove(stampPath(opt.DataDir, name)); err != nil && !os.IsNotExist(err) {
		return res, fmt.Errorf("remove stamp: %w", err)
	}
	return res, nil
}

func writeStamp(dataDir string, stamp Stamp) error {
	dir := stampDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create stamp dir: %w", err)
	}
	data, err := json.MarshalIndent(stamp, "", "  ")
	if err != nil {
		return err
	}
	path := stampPath(dataDir, stamp.Name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write stamp: %w", err)
	}
	return os.Rename(tmp, path)
}

// validateURL requires https, with one exception: loopback, so the test
// suite's httptest servers work. A catalog pin over plain http to anywhere
// else would make the pin moot.
func validateURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("install %s: bad url: %w", name, err)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost") {
		return nil
	}
	return fmt.Errorf("install %s: url must be https", name)
}

func validateTarget(srv *Server, dataDir string) error {
	if dataDir == "" {
		return errors.New("data directory is required")
	}
	if !filepath.IsAbs(dataDir) {
		return fmt.Errorf("data directory %q must be an absolute path", dataDir)
	}
	if filepath.Clean(dataDir) != dataDir {
		return fmt.Errorf("data directory %q is not a clean path", dataDir)
	}
	if !nameRe.MatchString(srv.Name) {
		return fmt.Errorf("install: invalid server name %q", srv.Name)
	}
	return nil
}

// download fetches the archive to the data dir's tmp area, hashing as it goes.
func download(ctx context.Context, srv *Server, p Platform, opt Options) (string, error) {
	client := opt.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "suwu-lsp")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", srv.Name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", srv.Name, resp.Status)
	}
	var body io.Reader = resp.Body
	if opt.Progress != nil {
		body = &countingReader{r: resp.Body, name: srv.Name, total: resp.ContentLength, cb: opt.Progress}
	}
	dir := filepath.Join(opt.DataDir, "tmp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create tmp dir: %w", err)
	}
	f, err := os.CreateTemp(dir, "lsp-"+srv.Name+"-")
	if err != nil {
		return "", fmt.Errorf("create download file: %w", err)
	}
	path := f.Name()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, MaxArchiveBytes+1))
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("download %s: %w", srv.Name, err)
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("download %s: %w", srv.Name, closeErr)
	}
	if n > MaxArchiveBytes {
		_ = os.Remove(path)
		return "", fmt.Errorf("download %s is larger than %d MiB", srv.Name, MaxArchiveBytes>>20)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(p.SHA256, actual) {
		_ = os.Remove(path)
		return "", fmt.Errorf("install %s: checksum mismatch (catalog %s, download %s)", srv.Name, p.SHA256, actual)
	}
	return path, nil
}

// extract unpacks the archive into stage, honouring Strip and refusing
// anything that could escape it. bin is the server's executable path within
// the stage directory, used by the single-file kinds.
func extract(p Platform, src, stage, bin string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	switch p.Archive {
	case ArchiveTarGz:
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("not a gzip stream: %w", err)
		}
		return extractTar(p, gz, stage)
	case ArchiveTarXz:
		xr, err := xz.NewReader(f)
		if err != nil {
			return fmt.Errorf("not an xz stream: %w", err)
		}
		return extractTar(p, xr, stage)
	case ArchiveZip:
		return extractZip(p, src, stage)
	case ArchiveGz:
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("not a gzip stream: %w", err)
		}
		return extractBare(gz, stage, bin)
	}
	return fmt.Errorf("unknown archive kind %q", p.Archive)
}

// extractBare writes a single decompressed stream as the stage directory's one
// file (rust-analyzer's .gz releases).
func extractBare(r io.Reader, stage, bin string) error {
	out, err := os.OpenFile(filepath.Join(stage, filepath.FromSlash(bin)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func extractTar(p Platform, r io.Reader, stage string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name, ok := memberName(hdr.Name, p.Strip)
		if !ok {
			continue
		}
		target, err := safeJoin(stage, name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, MaxArchiveBytes)); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			return fmt.Errorf("archive contains a %s entry (%s); refusing", linkKind(hdr.Typeflag), hdr.Name)
		}
	}
}

func linkKind(t byte) string {
	if t == tar.TypeSymlink {
		return "symlink"
	}
	return "hardlink"
}

func extractZip(p Platform, src, stage string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	for _, f := range zr.File {
		name, ok := memberName(f.Name, p.Strip)
		if !ok {
			continue
		}
		target, err := safeJoin(stage, name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive contains a symlink entry (%s); refusing", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(in, MaxArchiveBytes))
		_ = in.Close()
		if copyErr != nil {
			_ = out.Close()
			return copyErr
		}
		if err := out.Close(); err != nil {
			return err
		}
	}
	return nil
}

// memberName applies Strip and rejects names that could escape the stage
// directory. It reports false for entries to skip (empty after stripping).
func memberName(name string, strip int) (string, bool) {
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	if name == "" || strings.HasPrefix(name, "/") {
		return "", false
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == ".." || part == "" {
			return "", false
		}
	}
	if strip > 0 {
		if len(parts) <= strip {
			return "", false
		}
		parts = parts[strip:]
	}
	joined := strings.Join(parts, "/")
	if joined == "" {
		return "", false
	}
	return joined, true
}

func safeJoin(stage, name string) (string, error) {
	target := filepath.Join(stage, filepath.FromSlash(name))
	if err := bindir.Within(stage, target); err != nil {
		return "", fmt.Errorf("archive member %s escapes the install directory", name)
	}
	return target, nil
}

// countingReader reports download progress without changing the byte stream.
type countingReader struct {
	r     io.Reader
	name  string
	done  int64
	total int64
	cb    func(string, int64, int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.done += int64(n)
	c.cb(c.name, c.done, c.total)
	return n, err
}
