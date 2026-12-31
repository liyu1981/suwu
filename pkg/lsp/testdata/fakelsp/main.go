// Command fakelsp is a minimal language server used by the manager tests. It
// speaks just enough JSON-RPC over stdio to prove the bridge works: it answers
// initialize and shutdown, exits on exit, and dies on stdin EOF.
//
// Behaviour is steered with environment variables:
//
//	FAKE_PIDFILE       write the process id to this file on start
//	FAKE_ENV_FILE      write PATH (and ASDF_DATA_DIR, if set) to this file as
//	                   JSON on start, so tests can see the spawned env
//	FAKE_CRASH=1       exit(1) immediately without reading anything
//	FAKE_IGNORE_EXIT=1 never answer shutdown and never exit on exit
//	FAKE_IGNORE_TERM=1 ignore SIGTERM (forces the SIGKILL escalation)
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"
)

func main() {
	if pf := os.Getenv("FAKE_PIDFILE"); pf != "" {
		_ = os.WriteFile(pf, []byte(strconv.Itoa(os.Getpid())), 0o644)
	}
	if ef := os.Getenv("FAKE_ENV_FILE"); ef != "" {
		env := map[string]string{"PATH": os.Getenv("PATH")}
		if v, ok := os.LookupEnv("ASDF_DATA_DIR"); ok {
			env["ASDF_DATA_DIR"] = v
		}
		if raw, err := json.Marshal(env); err == nil {
			_ = os.WriteFile(ef, raw, 0o644)
		}
	}
	if os.Getenv("FAKE_CRASH") == "1" {
		os.Exit(1)
	}
	if os.Getenv("FAKE_IGNORE_TERM") == "1" {
		signal.Ignore(syscall.SIGTERM)
	}
	ignoreExit := os.Getenv("FAKE_IGNORE_EXIT") == "1"

	r := bufio.NewReader(os.Stdin)
	for {
		msg, err := readMessage(r)
		if err != nil {
			// The bridge closed our stdin: that is the goodbye, leave.
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(msg, &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			writeMessage(os.Stdout, mustJSON(map[string]any{
				"jsonrpc": "2.0",
				"id":      json.RawMessage(req.ID),
				"result":  map[string]any{"capabilities": map[string]any{}},
			}))
		case "shutdown":
			if !ignoreExit && len(req.ID) > 0 {
				writeMessage(os.Stdout, mustJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(req.ID),
					"result":  nil,
				}))
			}
		case "exit":
			if !ignoreExit {
				os.Exit(0)
			}
		}
	}
}

func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil, err
		}
		trimmed := trimCRLF(line)
		if trimmed == "" {
			break
		}
		if n, ok := contentLength(trimmed); ok {
			length = n
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("no Content-Length")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeMessage(w io.Writer, msg []byte) {
	fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(msg))
	_, _ = w.Write(msg)
}

func contentLength(header string) (int, bool) {
	const prefix = "Content-Length: "
	if len(header) <= len(prefix) || header[:len(prefix)] != prefix {
		return 0, false
	}
	n, err := strconv.Atoi(header[len(prefix):])
	if err != nil {
		return 0, false
	}
	return n, true
}

func trimCRLF(b []byte) string {
	s := string(b)
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func mustJSON(v any) []byte {
	out, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return out
}
