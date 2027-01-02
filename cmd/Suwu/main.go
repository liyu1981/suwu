// Command suwu is the standalone Suwu terminal server. It serves a full
// terminal emulator in the browser, backed by a real shell PTY over
// WebSocket, protected by a per-run same-origin token.
//
// Usage:
//
//	suwu help           # show this help
//	suwu serve          # run the server (reads SUWU_DEV from .env)
//	suwu gencerts       # interactive TLS certificate generation (local CA)
//	suwu version        # print version and exit
//	suwu onboard        # interactive setup wizard
//	suwu onboard --tools # update only one wizard section
//	suwu daemon {start|stop|restart|status|logs}  # manage background server
//
//	SERVER_MODE=http HTTP_PORT=3000 suwu serve   # plain HTTP on a custom port
//	HOST=0.0.0.0 suwu serve                     # bind all interfaces
//
// SUWU_DEV=true in the .env file enables the dev banner and air rebuild
// message. Configuration is resolved in order of precedence:
// shell environment, then ./.env (project), then ~/.suwu/suwu.env
// (user-global, written by 'suwu onboard' and 'suwu gencerts'). TLS
// certificates come from TLS_CERT_FILE/TLS_KEY_FILE when set, falling back
// to the default pair 'suwu gencerts' writes into ~/.suwu/cert/.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"suwu/pkg/assets"
	"suwu/pkg/auth"
	"suwu/pkg/bindir"
	"suwu/pkg/certs"
	"suwu/pkg/diagnostics"
	"suwu/pkg/envfile"
	"suwu/pkg/forward"
	"suwu/pkg/gencerts"
	"suwu/pkg/logging"
	"suwu/pkg/notify"
	"suwu/pkg/pty"
	"suwu/pkg/server"
	"suwu/pkg/session"
	"suwu/pkg/staticserve"
	"suwu/pkg/suwudir"
	"suwu/pkg/version"
	"suwu/pkg/xdisplay"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
			serveMain()
			return
		case "static-serve":
			if err := staticServeCmd(os.Args[2:]); err != nil {
				log.Fatalf("static-serve: %v", err)
			}
			return
		case "gencerts":
			if err := gencerts.Run(os.Args[2:]); err != nil {
				if errors.Is(err, gencerts.ErrAborted) {
					return
				}
				log.Fatalf("gencerts: %v", err)
			}
			return
		case "help", "-h", "--help":
			if len(os.Args) > 2 {
				printSubcommandHelp(os.Args[2])
			} else {
				printUsage()
			}
			return
		case "version", "-v", "--version":
			fmt.Printf("suwu %s\n", version.Version)
			return
		case "onboard":
			if err := onboard(os.Args[2:]); err != nil {
				log.Fatalf("onboard: %v", err)
			}
			return
		case "change-password":
			if err := changePassword(os.Args[2:]); err != nil {
				log.Fatalf("change-password: %v", err)
			}
			return
		case "install-to":
			if err := installToCmd(os.Args[2:]); err != nil {
				log.Fatalf("install-to: %v", err)
			}
			return
		case "daemon":
			if err := daemon(os.Args[2:]); err != nil {
				log.Fatalf("daemon: %v", err)
			}
			return
		case "service-install":
			if err := serviceInstallMain(os.Args[2:]); err != nil {
				log.Fatalf("service-install: %v", err)
			}
			return
		case "send":
			if err := sendMsg(os.Args[2:]); err != nil {
				log.Fatalf("send: %v", err)
			}
			return
		case "open":
			if err := openMain(os.Args[2:]); err != nil {
				log.Fatalf("open: %v", err)
			}
			return
		case "gitgraph":
			if err := gitgraphMain(os.Args[2:]); err != nil {
				log.Fatalf("gitgraph: %v", err)
			}
			return
		case "diff":
			if err := diffMain(os.Args[2:]); err != nil {
				log.Fatalf("diff: %v", err)
			}
			return
		case "code":
			if err := codeMain(os.Args[2:]); err != nil {
				log.Fatalf("code: %v", err)
			}
			return
		case "forward":
			if err := forwardCmd(os.Args[2:]); err != nil {
				log.Fatalf("forward: %v", err)
			}
			return
		case "upgrade":
			if err := upgradeCmd(os.Args[2:]); err != nil {
				log.Fatalf("upgrade: %v", err)
			}
			return
		case "use":
			if err := useCmd(os.Args[2:]); err != nil {
				log.Fatalf("use: %v", err)
			}
			return
		case "agent":
			if err := agentCmd(os.Args[2:]); err != nil {
				log.Fatalf("agent: %v", err)
			}
			return
		case "gq":
			os.Exit(gqMain(os.Args[2:]))
		case "hc":
			// The herdr-core client (`hc`): run the managed binary.
			os.Exit(hcMain(os.Args[2:]))
		case "install":
			if err := installCmd(os.Args[2:]); err != nil {
				log.Fatalf("install: %v", err)
			}
			return
		case "ext-run":
			if err := extRunCmd(os.Args[2:]); err != nil {
				log.Fatalf("%v", err)
			}
			return
		case "background":
			os.Exit(backgroundMain(os.Args[2:]))
		case "tools":
			os.Exit(toolsMain(os.Args[2:]))
		case "exec":
			os.Exit(execMain(os.Args[2:]))
		case "auth":
			os.Exit(authMain(os.Args[2:]))
		default:
			// Unknown subcommand: if it looks like a flag, assume
			// the user forgot "serve" and try to run the server.
			if !strings.HasPrefix(os.Args[1], "-") {
				printUsage()
				return
			}
			serveMain()
			return
		}
	}
	printUsage()
}

func printUsage() {
	fmt.Print(`Suwu — browser terminal emulator backed by a real shell PTY.

Usage:
  suwu help                show this help
  suwu serve [--env-file <path>]
                           run the server (reads SUWU_DEV from .env)
                           [--env-file] project .env path (default .env);
                           when explicitly set, the global env is skipped
  suwu static-serve [flags] <dir>
                           serve a folder at /staticserve/<id>/ through the
                           running server; --list, --pause, --resume, --remove
  suwu send [--sock <path>] [<message>]
                           send a notification to the running server;
                           reads stdin as one message if no message is given
                           (e.g. cat log | suwu send); max 1 MiB encoded JSON,
                           oversized messages are rejected without sending
  suwu open [--sock <path>] <path>
                           open a file or directory in the running Suwu session
  suwu gitgraph [--sock <path>] <dir>
                           open git graph for a repository directory
  suwu diff [--sock <path>] <file1> <file2>
                           open a side-by-side diff view between two files
  suwu code [--sock <path>] <path[:start[-end][,start[-end]]...]>... | <dir>
                           open files in the Code Explorer with highlighted lines;
                           a single directory opens it rooted there
  suwu forward [flags] <localport> [targethost] <targetport>
                           create TCP/UDP port forwarding through the server
  suwu gencerts [--hosts <list>] [--out <dir>] [--no-env] [--force]
                           generate a TLS certificate pair (interactive by default)
  suwu version             print version and exit
  suwu onboard [--server|--password|--tls|--runtime|--tools]
                           interactive setup wizard; pass section flags to
                           update only those parts of the configuration
  suwu change-password     change the web access password (shortcut for
                           'suwu onboard --password'); every signed-in device
                           is signed out and asked for the new password
  suwu install-to [--port <n>] [--identity <file>] <user>@<host>
                           copy this binary to a remote machine and run its
                           onboarding wizard over SSH; the transfer is refused
                           when the platforms do not match (see
                           'suwu help install-to')
  suwu daemon {start|stop|restart|status|logs}
                           manage a background daemon (default data: ~/.suwu)
  suwu upgrade [--check] [--force]
                           check for updates and upgrade if available
  suwu use [--sock <path>] <command> [args...]
                           run command with DISPLAY set to available X display
  suwu agent [--list|--print] [--agent <ids>] [--global] [--force] [--dir <path>]
                           detect AI coding agents and install the suwu-tools
                           skill into this repository (TUI by default)
  suwu gq [flags] <script.js>
                           run a JavaScript file in a request-scoped QuickJS
                           sandbox (see 'suwu help gq')
  suwu hc [args...]
                           run the managed herdr-core ('hc'): the daemon behind
                           the Baikal tile, e.g. 'suwu hc ls --json',
                           'suwu hc run --bg --name claude claude'
                           (resolved from SUWU_HC_BIN, ~/.suwu/bin, PATH, or the
                           pinned release Suwu carries)
  suwu install [flags] [<name>...]
                           install a background or an extension into the data
                           directory, from a zip or the GitHub catalog; bare
                           'suwu install' opens a picker (see 'suwu help install')
  suwu ext-run [flags] <ext_id> <command> [args...]
                           run a command an extension registers, in the current
                           directory; e.g. 'suwu ext-run bento new deck.bento.html'
                           (see 'suwu ext-run --list <ext_id>')
  suwu background build <file.wgsl>
                           compile a background's WGSL graph to stdout
                           (see 'suwu help background')
  suwu tools <list|install|update|remove|path> [flags]
                           install and manage the tools Suwu knows (rg, fzf,
                           asdf, witr, pig, herdr, herdr-core) in ~/.suwu/bin
                           (see 'suwu help tools')
  suwu exec <tool> [args...]
                           run the copy of a tool that Suwu manages, never the
                           one on PATH (see 'suwu help exec')
  suwu auth <ls|rm> [flags]
                           list the devices signed in to this server, and revoke
                           one (see 'suwu help auth')

Configuration precedence:
  --env-file explicitly given → that file only
  --env-file default (empty) → ./.env → ~/.suwu/suwu.env → defaults
  SUWU_DEV=true              → ./.env only (global skipped)
TLS: TLS_CERT_FILE/TLS_KEY_FILE, else the default pair in ~/.suwu/cert/
HTTP: SERVER_MODE selects https, http, or https+http; HTTPS_PORT defaults to 8181 and HTTP_PORT to 8180.
`)
}

func printSubcommandHelp(cmd string) {
	switch cmd {
	case "serve":
		fmt.Print(`Usage: suwu serve [flags]

Run the Suwu terminal server.

Flags:
  --env-file <path>    Path to a .env file to load (default .env;
                       when explicitly set, the global env is skipped)

Environment variables:
  SERVER_MODE          https, http, or https+http (default https)
  HTTPS_PORT           HTTPS listener port (default 8181)
  HTTP_PORT            HTTP listener port (default 8180)
  HOST                 Bind address (default 127.0.0.1)
  EXTRA_HOSTS          Comma-separated extra hostnames/IPs to allow, e.g.
                       EXTRA_HOSTS=example.com,*.example.net
                       Supports wildcards: * (all), *.example.com, example.*
  AUTH_PASS            SHA-256 hash of the required web access password;
                       configured by 'suwu onboard'
  SESSION_TTL          Idle session timeout (default 24h, e.g. 30m, 12h)
  SUWU_DEV=true        Enable the dev banner and air rebuild message
  SUWU_LOG_LEVEL       Log level: debug, info, warn, error (default: error)
  TLS_CERT_FILE        TLS certificate file path
  TLS_KEY_FILE         TLS key file path
  SUWU_SOCK_PATH       Unix socket path (default: <data dir>/suwu.sock)

Server modes:
  https (default)      HTTPS only; certs are required.
  http                 HTTP only; certificates are not needed.
  https+http           HTTPS and HTTP at the same time; certs are required.

Examples:
  suwu serve                                      # HTTPS on :8181
  SERVER_MODE=http suwu serve                    # HTTP on :8180
  SERVER_MODE=http HTTP_PORT=9090 suwu serve     # HTTP on :9090
  SERVER_MODE=https+http suwu serve              # HTTPS :8181 + HTTP :8180
  suwu serve --env-file /path/to/.env
`)
	case "static-serve":
		fmt.Print(`Usage: suwu static-serve [flags] <dir>

Serve a folder through a running Suwu server at /staticserve/<id>/.
The id is derived from the last path element; conflicts get myweb1,
myweb2, ... The browser is notified and opens the Static Browser tile.
Re-running the same directory reuses its entry and notifies again.

The server must already be running.

Flags:
  --list               List active static serves
  --pause <id>         Pause a static serve
  --resume <id>        Resume a paused static serve
  --remove <id>        Remove a static serve (--stop is an alias)
  --new                Create a duplicate entry for an already-served dir
  --json               Print the raw JSON response
  --sock <path>        Path to the notify socket (default: <data dir>/suwu.sock)

Examples:
  suwu static-serve ./website
  suwu static-serve --list
  suwu static-serve --pause myweb
  suwu static-serve --remove myweb
`)
	case "send":
		fmt.Print(`Usage: suwu send [flags] [<message>]

Send a notification to the running Suwu server. The message is displayed
in the browser notification panel. With no message argument, reads stdin to EOF
and sends it as one message, preserving internal newlines. One final newline
is removed. For both arguments and stdin, the JSON-encoded notification must
not exceed 1 MiB (1048576 bytes), including escaping and metadata. Oversized
messages are rejected before sending; no part of the message is sent.

Flags:
  --sock <path>    Path to the notify socket (default: <data dir>/suwu.sock,
                   or $SUWU_SOCK_PATH)

Examples:
  suwu send "Hello from CLI"
  echo "build complete" | suwu send
  cat log.txt | suwu send
`)
	case "open":
		fmt.Print(`Usage: suwu open [flags] <path>

Open a file or directory in the running Suwu session. Sends a notification
to the browser which can open the file in the file browser or viewer.

Flags:
  --sock <path>    Path to the notify socket (default: <data dir>/suwu.sock,
                   or $SUWU_SOCK_PATH)

Examples:
  suwu open /home/user/project
  suwu open ~/Documents/report.pdf
`)
	case "forward":
		fmt.Print(`Usage: suwu forward [flags] <localport> [targethost] <targetport>

Create TCP/UDP port forwarding through the running Suwu server.
The server must be running for this command to work.

Flags:
  --proto <tcp|udp>    Protocol (default tcp)
  --stop <port>        Stop forward by local port
  --list               List all active forwards
  --sock <path>        Path to the notify socket (default: <data dir>/suwu.sock)

Examples:
  suwu forward 23000 localhost 3000
  suwu forward 23000 192.168.1.10 3000
  suwu forward --proto udp 23000 localhost 3000
  suwu forward --stop 23000
  suwu forward --list
`)
	case "diff":
		fmt.Print(`Usage: suwu diff [flags] <file1> <file2>

Open a side-by-side diff view between two files in the browser.
Sends a notification to the running server which opens a diff tile.

Flags:
  --sock <path>    Path to the notify socket (default: <data dir>/suwu.sock,
                   or $SUWU_SOCK_PATH)

Examples:
  suwu diff old.go new.go
  suwu diff ~/project/v1.go ~/project/v2.go
`)
	case "code":
		fmt.Print(`Usage: suwu code [flags] <path[:ranges]>... | <dir>

Open one or more files in the Code Explorer tile. Each argument is a file
path optionally followed by ':' and a comma-separated list of line ranges
to highlight, e.g. path:50-55,40-41. A bare path opens without highlights.

Passing a single directory instead opens the Code Explorer with no file and
that directory as its default directory (use '.' for the current directory).
For file arguments the default directory is the first file's base directory.

Flags:
  --sock <path>    Path to the notify socket (default: <data dir>/suwu.sock,
                   or $SUWU_SOCK_PATH)

Examples:
  suwu code README.md
  suwu code src/a.ts:10-20 src/b.ts
  suwu code /home/me/notes.md:50-55,40-41
  suwu code .
  suwu code src
`)
	case "gencerts":
		fmt.Print(`Usage: suwu gencerts [flags]

Generate a TLS certificate pair for HTTPS access. Creates a local CA
and signs a leaf certificate for your machine.

Flags:
  --hosts <list>    Comma-separated list of hostnames/IPs
  --out <dir>       Output directory (default ~/.suwu/cert/)
  --no-env          Don't write cert paths to ~/.suwu/suwu.env
  --force           Overwrite existing certificates

Examples:
  suwu gencerts
  suwu gencerts --hosts localhost,192.168.1.100
  suwu gencerts --out /tmp/certs
`)
	case "onboard":
		printOnboardUsage()
	case "change-password":
		printChangePasswordUsage()
	case "install-to":
		printInstallToUsage()
	case "daemon":
		fmt.Print(`Usage: suwu daemon <command>

Manage a background Suwu server daemon.

Commands:
  start       Start the daemon
  stop        Stop the daemon
  restart     Restart the daemon
  status      Show daemon status
  logs        Follow daemon logs
  install     Install the background service (if available)
  uninstall   Remove the background service

When a background service (systemd user service, launchd agent, or Task
Scheduler task) is installed, the standard subcommands are delegated to it
automatically. On Windows the embedded Go manager owns start/stop/status —
the task is only a logon trigger.

Examples:
  suwu daemon start
  suwu daemon status
  suwu daemon logs
  suwu daemon install
`)
	case "upgrade":
		fmt.Print(`Usage: suwu upgrade [flags]

Check for updates and upgrade the binary if a newer version is available.
If the daemon is running, it will be stopped before the upgrade and
restarted afterwards.

Flags:
  --check     Check for updates without downloading or upgrading
  --force     Re-download even if already up to date

Examples:
  suwu upgrade
  suwu upgrade --check
  suwu upgrade --force
`)
	case "use":
		fmt.Print(`Usage: suwu use [--sock <path>] <command> [args...]

Run a command with DISPLAY set to an available X display.
Shows a TUI to select which display to use.

Flags:
  --sock <path>    Path to the notify socket (default ~/.suwu/suwu.sock)

Examples:
  suwu use chromium --new-window https://www.google.com
  suwu use firefox
  suwu use xterm
`)
	case "agent":
		printAgentUsage()
	case "ext-run":
		printExtRunUsage()
	case "gq":
		fmt.Print(gqUsageText)
	case "install":
		printInstallUsage()
	case "background":
		printBackgroundUsage()
	case "tools":
		printToolsUsage()
	case "exec":
		printExecUsage()
	case "auth":
		printAuthUsage()
	default:
		fmt.Printf("Unknown subcommand: %s\nRun 'suwu help' for usage.\n", cmd)
	}
}

func serveMain() {
	logging.Init()

	// Hidden debug flags are stripped before the flag package sees the
	// arguments, so they stay out of `suwu serve -h`. See debug_flags.go.
	debugCfg, rest, err := parseDebugFlags(os.Args[1:])
	if err != nil {
		log.Fatalf("serve: %v", err)
	}
	os.Args = append([]string{os.Args[0]}, rest...)

	envFile := flag.String("env-file", "", "path to a .env file to load (default .env; when explicitly set, the global env is skipped)")
	flag.Parse()

	logging.Debug("pre-env state",
		slog.String("env-file-flag", *envFile),
		slog.String("SUWU_DEV", os.Getenv("SUWU_DEV")),
		slog.String("SERVER_MODE", os.Getenv("SERVER_MODE")),
		slog.String("HTTPS_PORT", os.Getenv("HTTPS_PORT")),
		slog.String("HTTP_PORT", os.Getenv("HTTP_PORT")),
		slog.String("HOST", os.Getenv("HOST")),
		slog.String("SUWU_LOG_LEVEL", os.Getenv("SUWU_LOG_LEVEL")),
	)

	// Resolve the project env file: explicit --env-file wins, else .env.
	projectEnv := *envFile
	if projectEnv == "" {
		projectEnv = ".env"
	}

	if *envFile != "" {
		logging.Debug("loading project env (explicit --env-file, overrides existing)",
			slog.String("path", projectEnv),
		)
		if err := envfile.LoadForce(projectEnv); err != nil {
			log.Fatalf("envfile: %v", err)
		}
	} else {
		logging.Debug("loading project env",
			slog.String("path", projectEnv),
		)
		if err := envfile.Load(projectEnv); err != nil {
			log.Fatalf("envfile: %v", err)
		}
	}
	logging.Debug("after project env",
		slog.String("SUWU_DEV", os.Getenv("SUWU_DEV")),
		slog.String("SERVER_MODE", os.Getenv("SERVER_MODE")),
		slog.String("HTTPS_PORT", os.Getenv("HTTPS_PORT")),
		slog.String("HTTP_PORT", os.Getenv("HTTP_PORT")),
		slog.String("HOST", os.Getenv("HOST")),
		slog.String("SUWU_LOG_LEVEL", os.Getenv("SUWU_LOG_LEVEL")),
	)

	// Load the user-global ~/.suwu/suwu.env only when no explicit
	// --env-file was given and SUWU_DEV is not set.
	if *envFile == "" && os.Getenv("SUWU_DEV") != "true" {
		if dir, err := suwudir.DataDir(); err == nil {
			globalEnv := suwudir.ConfigFile(dir)
			logging.Debug("loading global env",
				slog.String("path", globalEnv),
			)
			if err := envfile.Load(globalEnv); err != nil {
				log.Fatalf("envfile: %v", err)
			}
			logging.Debug("after global env",
				slog.String("SUWU_DEV", os.Getenv("SUWU_DEV")),
				slog.String("SERVER_MODE", os.Getenv("SERVER_MODE")),
				slog.String("HTTPS_PORT", os.Getenv("HTTPS_PORT")),
				slog.String("HTTP_PORT", os.Getenv("HTTP_PORT")),
				slog.String("HOST", os.Getenv("HOST")),
				slog.String("SUWU_LOG_LEVEL", os.Getenv("SUWU_LOG_LEVEL")),
			)
		}
	} else {
		logging.Debug("skipping global env",
			slog.Bool("env-file-explicit", *envFile != ""),
			slog.String("SUWU_DEV", os.Getenv("SUWU_DEV")),
		)
	}

	// Re-init logger now that SUWU_LOG_LEVEL is loaded from env.
	logging.Reinit()

	slog.Info("env loaded",
		"SUWU_DEV", os.Getenv("SUWU_DEV"),
		"SERVER_MODE", os.Getenv("SERVER_MODE"),
		"HTTPS_PORT", os.Getenv("HTTPS_PORT"),
		"HTTP_PORT", os.Getenv("HTTP_PORT"),
		"HOST", os.Getenv("HOST"),
		"SUWU_LOG_LEVEL", os.Getenv("SUWU_LOG_LEVEL"),
	)

	if err := run(debugCfg); err != nil {
		log.Fatal(err)
	}
}

func run(debugCfg debugConfig) error {
	dev := os.Getenv("SUWU_DEV") == "true"
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("SERVER_MODE")))
	if mode == "" {
		mode = "https"
	}
	if mode != "https" && mode != "http" && mode != "https+http" {
		return fmt.Errorf("invalid SERVER_MODE %q: must be https, http, or https+http", mode)
	}

	var httpsPort, httpPort int
	if mode == "https" || mode == "https+http" {
		httpsPort = parsePort(os.Getenv("HTTPS_PORT"), 8181, "HTTPS_PORT")
	}
	if mode == "http" || mode == "https+http" {
		httpPort = parsePort(os.Getenv("HTTP_PORT"), 8180, "HTTP_PORT")
	}
	if mode == "https+http" && httpsPort == httpPort {
		return fmt.Errorf("HTTPS_PORT and HTTP_PORT must be different when SERVER_MODE=https+http")
	}

	cfg, err := auth.CreateConfig(nil)
	if err != nil {
		return err
	}

	// Assets are always embedded: dev hot reload (air) rebuilds the web tree
	// and the binary together before restarting.
	sub, err := fs.Sub(assets.FS, "web")
	if err != nil {
		return err
	}

	// Data directory (default ~/.suwu, override with SUWU_VAR).
	dataDir, err := suwudir.DataDir()
	if err != nil {
		return fmt.Errorf("resolve data directory: %w", err)
	}

	// Tools installed into <dataDir>/bin are on this process's PATH from here on,
	// so every child — a PTY session, a git hook, `suwu gq` — finds them without
	// an rc file. The same directory is written into the user's rc files below:
	// shells opened outside Suwu get the tools too, without an opt-in toggle.
	if bindir.PrependProcessPATH(bindir.Dir(dataDir)) {
		logging.Debug("prepended the managed tool directory to PATH",
			slog.String("dir", bindir.Dir(dataDir)))
	}
	if info, statErr := os.Stat(bindir.Dir(dataDir)); statErr == nil && info.IsDir() {
		if changed, pathErr := bindir.EnsurePath(bindir.Dir(dataDir), bindir.ToolsBlock); pathErr != nil {
			logging.Debug("could not add the managed tool directory to the shell PATH",
				slog.String("error", pathErr.Error()))
		} else if len(changed) > 0 {
			logging.Debug("added the managed tool directory to the shell PATH",
				slog.String("files", strings.Join(changed, ", ")))
		}
	}

	// Keyed PTY sessions with server-side terminal state (libghostty-vt), so
	// a browser refresh reattaches to the same shell with its screen and
	// scrollback intact. Closed explicitly on every exit path below (no
	// defer): a wedged close must not depend on unwinding order.
	//
	// The compiled terminal engine is cached under the data directory: the
	// embedded wasm takes ~0.6 s to compile, and restarts are frequent during
	// upgrades.
	sessions, err := session.NewManager(session.WithWasmCacheDir(filepath.Join(dataDir, "wasm-cache")))
	if err != nil {
		return err
	}

	// Opt-in introspection (hidden --pprof flag): a loopback pprof listener plus
	// periodic heap/goroutine snapshots under the data directory. Deliberately
	// after the data dir is known and before the server starts serving, so a
	// snapshot taken at startup already includes the compiled terminal engine.
	var diag *diagnostics.Diagnostics
	if debugCfg.Enabled {
		diag, err = diagnostics.Start(context.Background(), diagnostics.Options{
			Addr:     debugCfg.Addr,
			Interval: debugCfg.Interval,
			Dir:      filepath.Join(dataDir, "debug"),
			Keep:     debugCfg.Keep,
			// Counters this package cannot see: what the sessions and the
			// WebSocket layer are actually holding. Open fds are collected by
			// the snapshot itself.
			Extra: func() map[string]any {
				stats := sessions.Stats()
				return map[string]any{
					"sessions": stats.Live,
					"attached": stats.Attached,
					"wsConns":  server.ConnCount(),
				}
			},
		})
		if err != nil {
			sessions.Close()
			return fmt.Errorf("diagnostics: %w", err)
		}
	}

	// One shutdown path for everything opened above: the debug listener (when
	// enabled) then the sessions. Explicit, never deferred — a wedged close must
	// not depend on unwinding order. `closeBaikal` is filled in once the server
	// exists (Baikal's herdr-core clients are child processes; leaving them
	// behind would orphan a `herdr-core connect` per open session).
	var closeBaikal func()
	shutdown := func() {
		if diag != nil {
			_ = diag.Close()
		}
		sessions.Close()
		if closeBaikal != nil {
			closeBaikal()
		}
	}

	// SESSION_TTL overrides the default idle session timeout (24h).
	if ttlStr := os.Getenv("SESSION_TTL"); ttlStr != "" {
		if d, err := time.ParseDuration(ttlStr); err == nil && d > 0 {
			sessions.SetTTL(d)
		} else {
			slog.Warn("invalid SESSION_TTL, using default", "value", ttlStr, "error", err)
		}
	}

	notifySock, err := notify.SocketPath()
	if err != nil {
		shutdown()
		return err
	}
	notifyListener, err := notify.NewListener(notifySock)
	if err != nil {
		shutdown()
		return err // already prefixed with the socket path and a way out
	}

	forwardManager := forward.NewManager()
	forwardManager.SetOnAutoRemove(func(id string, reason string) {
		notifyListener.Broadcast(notify.Notification{
			Message: fmt.Sprintf("Forward removed: %s (%s)", id, reason),
		})
	})
	registerForwardHandlers(notifyListener, forwardManager)
	registerXDisplayHandlers(notifyListener)

	srv := server.New(cfg, sub, sessions, notifyListener, forwardManager, dataDir)
	closeBaikal = srv.CloseBaikal
	registerStaticServeHandlers(notifyListener, srv.StaticServe())
	registerAuthHandlers(notifyListener, srv)
	srv.StartDBCleanup()
	srv.StartSFTPCleanup()

	handler := srv.Handler()

	// Resolve TLS certificates only for modes that serve HTTPS. HTTP-only mode
	// deliberately does not require certificates to exist.
	var certFile, keyFile, tlsSource string
	if mode == "https" || mode == "https+http" {
		certFile, keyFile, tlsSource, err = resolveTLS()
		if err != nil {
			shutdown()
			return fmt.Errorf("SERVER_MODE=%s requires TLS certificates: %w\nhint: run 'suwu gencerts' to create a certificate pair, or use SERVER_MODE=http for plain HTTP", mode, err)
		}
		// A phone can only stop warning about a self-signed certificate by
		// trusting the CA behind it, and fetching that CA from the phone is the
		// hard part — so publish it at /ca.crt when it really signed this leaf.
		srv.SetCACertificate(localCACertificate(certFile))
	}

	// Build the list of servers to start. ReadHeaderTimeout bounds slow-loris
	// header reads without affecting WebSocket connections (which are hijacked
	// after the handshake).
	var listeners []srvListener
	newHTTPServer := func(port int) *http.Server {
		return &http.Server{
			Addr:              net.JoinHostPort(cfg.BindHost, strconv.Itoa(port)),
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		}
	}

	if mode == "https" || mode == "https+http" {
		listeners = append(listeners, srvListener{
			server: newHTTPServer(httpsPort),
			useTLS: true,
			port:   httpsPort,
			source: tlsSource,
		})
	}
	if mode == "http" || mode == "https+http" {
		listeners = append(listeners, srvListener{
			server: newHTTPServer(httpPort),
			useTLS: false,
			port:   httpPort,
			source: "SERVER_MODE",
		})
	}

	errCh := make(chan error, 1)
	for _, l := range listeners {
		l := l
		go func() {
			var err error
			if l.useTLS {
				err = l.server.ListenAndServeTLS(certFile, keyFile)
			} else {
				err = l.server.ListenAndServe()
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	printBanner(dev, cfg, listeners)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-errCh:
		shutdown()
		return fmt.Errorf("%w\nhint: another server may already be running; check HTTPS_PORT and HTTP_PORT",
			err)
	case <-ctx.Done():
	}

	fmt.Println("\n\nShutting down...")
	// Watchdog: air (dev) waits for this process to exit before it can
	// rebuild and restart. A wedged close (PTY, WASM runtime, socket) must
	// never block that hand-off, so force the exit after a short grace
	// period no matter what the graceful path below is doing.
	go func() {
		time.Sleep(5 * time.Second)
		fmt.Println("  shutdown exceeded 5s; forcing exit")
		os.Exit(0)
	}()
	xdisplay.StopDisplay() // kill Xorg first — don't orphan it
	server.CloseAll()
	srv.CloseDB()
	srv.CloseSFTP()
	srv.CloseStatic()
	srv.CloseTodoParser()
	shutdown()
	forwardManager.Close()
	notifyListener.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3_000_000_000)
	defer cancel()
	for _, l := range listeners {
		_ = l.server.Shutdown(shutdownCtx)
	}
	return nil
}

// resolveTLS decides which certificate pair the server should use.
// Precedence: TLS_CERT_FILE/TLS_KEY_FILE from the environment chain, then
// the default pair 'suwu gencerts' writes into the suwu cert directory.
// localCACertificate returns the PEM of Suwu's local CA when it signed the leaf at
// certFile, and nil otherwise (a certificate from another CA has no business being
// published as ours — a device that trusts it would still see a warning).
func localCACertificate(certFile string) []byte {
	dataDir, err := suwudir.DataDir()
	if err != nil {
		return nil
	}
	return certs.CACertForLeaf(certFile, certs.CADir(certs.CertDir(dataDir)))
}

func resolveTLS() (certFile, keyFile, source string, err error) {
	envCert, envKey := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	if envCert != "" || envKey != "" {
		if envCert == "" || envKey == "" {
			return "", "", "", errors.New("TLS_CERT_FILE and TLS_KEY_FILE must be set together")
		}
		certFile, err := certs.ExpandPath(envCert)
		if err != nil {
			return "", "", "", err
		}
		keyFile, err := certs.ExpandPath(envKey)
		if err != nil {
			return "", "", "", err
		}
		pairs := []struct{ path, label string }{
			{certFile, "TLS_CERT_FILE"},
			{keyFile, "TLS_KEY_FILE"},
		}
		for _, p := range pairs {
			if _, err := os.Stat(p.path); err != nil {
				return "", "", "", fmt.Errorf("%s: %w\nhint: run 'suwu gencerts' to create a certificate pair", p.label, err)
			}
		}
		return certFile, keyFile, "TLS_CERT_FILE/TLS_KEY_FILE", nil
	}

	dataDir, err := suwudir.DataDir()
	if err != nil {
		return "", "", "", fmt.Errorf("cannot determine data directory: %w", err)
	}
	certDir := certs.CertDir(dataDir)
	certPath, keyPath := certs.PairPaths(certDir)
	if _, err := os.Stat(certPath); err != nil {
		return "", "", "", fmt.Errorf("no certificates found in %s: %w\nhint: run 'suwu gencerts' to create a certificate pair", certDir, err)
	}
	if _, err := os.Stat(keyPath); err != nil {
		return "", "", "", fmt.Errorf("no key found in %s: %w\nhint: run 'suwu gencerts' to create a certificate pair", certDir, err)
	}
	return certPath, keyPath, "~/.suwu/cert", nil
}

func parsePort(value string, def int, name string) int {
	if value == "" {
		return def
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 65535 {
		log.Fatalf("%s must be an integer from 1 to 65535: %v", name, value)
	}
	return n
}

func formatURLHost(host string) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]"
	}
	return host
}

// srvListener describes one HTTP or HTTPS server instance.
type srvListener struct {
	server *http.Server
	useTLS bool
	port   int
	source string
}

func printBanner(dev bool, cfg *auth.Config, listeners []srvListener) {
	home, _ := pty.Home()

	fmt.Println("\n" + strings.Repeat("═", 60))
	fmt.Printf("  🚀 Suwu server%s\n", devLabel(dev))
	fmt.Println(strings.Repeat("═", 60))
	for _, l := range listeners {
		scheme := "http"
		if l.useTLS {
			scheme = "https"
		}
		fmt.Printf("\n  📺 Open: %s://%s:%d\n", scheme, formatURLHost(cfg.DisplayHost), l.port)
		if l.useTLS {
			fmt.Printf("  🔒 TLS enabled (certs from %s): browser clipboard APIs available\n", l.source)
		} else {
			fmt.Println("  📡 Plain HTTP: browser clipboard APIs unavailable outside localhost")
		}
	}
	fmt.Println("  📡 WebSocket PTY: same endpoint /ws")
	fmt.Println("  🔐 WebSocket auth: per-run same-origin token")
	fmt.Printf("  🐚 Shell: %s\n", pty.ShellPath())
	fmt.Printf("  📁 Home: %s\n", home)
	if dev {
		fmt.Println("  🔥 Dev mode: air rebuilds web + server and restarts on change")
	}
	fmt.Println("\n  ⚠️  This server provides shell access.")
	fmt.Printf("     It binds to %s and rejects cross-origin WebSockets.\n", cfg.BindHost)
	fmt.Printf("     Browser-visible hosts: this machine's own names and addresses.\n")
	if auth.IsWildcardBindHost(cfg.BindHost) || !auth.IsLoopbackHost(cfg.BindHost) {
		fmt.Println("     Binding beyond loopback exposes the shell to everyone who can reach this machine.")
	}
	fmt.Println("     Only use for local development.")
	fmt.Println(strings.Repeat("═", 60))
	fmt.Println("  Press Ctrl+C to stop.")
}

func devLabel(dev bool) string {
	if dev {
		return " (dev mode)"
	}
	return ""
}

func sendMsg(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	sock := fs.String("sock", "", "path to the notify socket (default: $SUWU_SOCK_PATH, else <data dir>/suwu.sock)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	sockPath, err := resolveSockPath(*sock)
	if err != nil {
		return err
	}

	// Positional args: send as a single message.
	if fs.NArg() > 0 {
		message := strings.Join(fs.Args(), " ")
		if err := sendTextMessage(sockPath, message); err != nil {
			return err
		}
		fmt.Printf("Sent: %s\n", message)
		return nil
	}

	if err := sendStdinMessage(sockPath, os.Stdin); err != nil {
		return err
	}
	fmt.Println("Sent 1 message")
	return nil
}

func sendStdinMessage(sockPath string, input io.Reader) error {
	// Bound the read as well as the encoded frame; JSON escaping can expand it.
	content, err := io.ReadAll(io.LimitReader(input, notify.MaxMessageBytes+2))
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	message := strings.TrimSuffix(string(content), "\n")
	if message == "" {
		return fmt.Errorf("usage: suwu send [--sock <path>] <message>\n       cat file | suwu send")
	}
	return sendTextMessage(sockPath, message)
}

func sendTextMessage(sockPath, message string) error {
	if len(message) > notify.MaxMessageBytes {
		return notify.MessageTooLargeError()
	}
	// A JSON envelope escapes embedded newlines so the line-framed socket
	// delivers the complete input as one notification, not one per line.
	data, err := json.Marshal(notify.Notification{Message: message})
	if err != nil {
		return fmt.Errorf("encode notification: %w", err)
	}
	return notify.Send(sockPath, string(data))
}

// openAction is the JSON payload sent by `suwu open`.
type openAction struct {
	Action  string      `json:"action"`
	Payload openPayload `json:"payload"`
}

type openPayload struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

// service-install installs the systemd user service for suwu.
func serviceInstallMain(args []string) error {
	return installUserService()
}

func openMain(args []string) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	sock := fs.String("sock", "", "path to the notify socket (default: $SUWU_SOCK_PATH, else <data dir>/suwu.sock)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return fmt.Errorf("usage: suwu open [--sock <path>] <path>")
	}
	rawPath := fs.Args()[0]

	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("stat %s: %w", absPath, err)
	}

	pathType := "file"
	if info.IsDir() {
		pathType = "dir"
	}

	action := openAction{
		Action: "open",
		Payload: openPayload{
			Type: pathType,
			Path: absPath,
		},
	}

	data, err := json.Marshal(action)
	if err != nil {
		return fmt.Errorf("marshal action: %w", err)
	}

	sockPath, err := resolveSockPath(*sock)
	if err != nil {
		return err
	}

	// Send the full Notification JSON so handleConn parses it with Data.
	n := notify.Notification{
		Message: fmt.Sprintf("Open %s: %s", pathType, absPath),
		Data:    data,
	}
	nJSON, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}

	if err := notify.Send(sockPath, string(nJSON)); err != nil {
		return err
	}
	fmt.Printf("Opened: %s (%s)\n", absPath, pathType)
	return nil
}

// gitgraphAction is the JSON payload sent by `suwu gitgraph`.
type gitgraphAction struct {
	Action  string          `json:"action"`
	Payload gitgraphPayload `json:"payload"`
}

type gitgraphPayload struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

func gitgraphMain(args []string) error {
	fs := flag.NewFlagSet("gitgraph", flag.ContinueOnError)
	sock := fs.String("sock", "", "path to the notify socket (default: $SUWU_SOCK_PATH, else <data dir>/suwu.sock)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() == 0 {
		return fmt.Errorf("usage: suwu gitgraph [--sock <path>] <dir>")
	}
	rawPath := fs.Args()[0]

	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		return fmt.Errorf("resolve path: %w", err)
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Errorf("stat %s: %w", absPath, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", absPath)
	}

	action := gitgraphAction{
		Action: "gitgraph",
		Payload: gitgraphPayload{
			Type: "gitgraph",
			Path: absPath,
		},
	}

	data, err := json.Marshal(action)
	if err != nil {
		return fmt.Errorf("marshal action: %w", err)
	}

	sockPath, err := resolveSockPath(*sock)
	if err != nil {
		return err
	}

	n := notify.Notification{
		Message: fmt.Sprintf("Git Graph: %s", absPath),
		Data:    data,
	}
	nJSON, err := json.Marshal(n)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}

	if err := notify.Send(sockPath, string(nJSON)); err != nil {
		return err
	}
	fmt.Printf("Git Graph: %s\n", absPath)
	return nil
}

func resolveSockPath(flagVal string) (string, error) {
	if flagVal != "" {
		return certs.ExpandPath(flagVal)
	}
	return notify.SocketPath()
}

// registerAuthHandlers exposes the login-session registry on the notify socket.
// The socket is user-only (0700), which is the authorization: `suwu auth` exists
// for the case where you cannot log in, so it cannot ask for a token.
func registerAuthHandlers(l *notify.Listener, srv *server.Server) {
	l.RegisterHandler("sessions-list", func(cmd notify.Command) notify.CommandResponse {
		sessions := srv.Sessions()
		list := make([]map[string]any, 0, len(sessions))
		for _, session := range sessions {
			list = append(list, map[string]any{
				"id":       session.ID,
				"label":    session.Label,
				"created":  session.Created.UTC().Format(time.RFC3339),
				"lastSeen": session.LastSeen.UTC().Format(time.RFC3339),
				"expires":  session.Expires.UTC().Format(time.RFC3339),
				"legacy":   session.Legacy,
			})
		}
		data, err := json.Marshal(map[string]any{"sessions": list})
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		return notify.CommandResponse{OK: true, Data: data}
	})
	l.RegisterHandler("sessions-revoke", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			ID   string `json:"id"`
			All  bool   `json:"all"`
			Hard bool   `json:"hard"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		if req.All {
			revoked := srv.RevokeAllSessions()
			return notify.CommandResponse{
				OK:      true,
				Data:    mustJSON(map[string]any{"revoked": revoked}),
				Message: "Devices signed out. Each one is asked for the password on its next request.",
			}
		}
		label, ok := srv.RevokeSession(req.ID)
		if !ok {
			return notify.CommandResponse{OK: false, Error: "no such session"}
		}
		return notify.CommandResponse{OK: true, Data: mustJSON(map[string]any{"revoked": 1, "label": label})}
	})
}

func registerForwardHandlers(l *notify.Listener, mgr *forward.Manager) {
	l.RegisterHandler("forward-start", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			LocalPort  int    `json:"localPort"`
			TargetHost string `json:"targetHost"`
			TargetPort int    `json:"targetPort"`
			Protocol   string `json:"protocol"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		if req.LocalPort < forward.MinPort || req.LocalPort > forward.MaxPort {
			return notify.CommandResponse{OK: false, Error: fmt.Sprintf("port must be between %d and %d", forward.MinPort, forward.MaxPort)}
		}
		if req.TargetPort < 1 || req.TargetPort > forward.MaxPort {
			return notify.CommandResponse{OK: false, Error: fmt.Sprintf("target port must be between 1 and %d", forward.MaxPort)}
		}
		proto := req.Protocol
		if proto == "" {
			proto = "tcp"
		}
		if err := forward.ValidateProtocol(proto); err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		host := req.TargetHost
		if host == "" {
			host = "localhost"
		}
		f, err := mgr.Start(forward.ForwardConfig{
			ExternalPort: req.LocalPort,
			InternalHost: host,
			InternalPort: req.TargetPort,
			Protocol:     proto,
		})
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		msg := fmt.Sprintf("Forward started: %d → %s:%d (%s)", req.LocalPort, host, req.TargetPort, proto)
		// Surface an action notification to the UI: the frontend's action
		// resolver can open the port-forwarding tile (auto-resolve is off by
		// default — the user clicks the action button instead).
		data, _ := json.Marshal(map[string]any{
			"action": "open",
			"payload": map[string]any{
				"type":       "forward",
				"localPort":  req.LocalPort,
				"targetHost": host,
				"targetPort": req.TargetPort,
				"protocol":   proto,
			},
		})
		l.Broadcast(notify.Notification{
			Message: msg,
			Data:    data,
		})
		return notify.CommandResponse{OK: true, ID: f.ID, Message: msg}
	})

	l.RegisterHandler("forward-stop", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			LocalPort int    `json:"localPort"`
			ID        string `json:"id"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		id := req.ID
		if id == "" && req.LocalPort > 0 {
			for _, f := range mgr.StatusAll() {
				if f.ExternalPort == req.LocalPort {
					id = f.ID
					break
				}
			}
		}
		if id == "" {
			return notify.CommandResponse{OK: false, Error: "no forward found"}
		}
		f, err := mgr.Stop(id)
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		_ = mgr.Remove(id)
		msg := fmt.Sprintf("Forward stopped: %d → %s:%d", f.ExternalPort, f.InternalHost, f.InternalPort)
		// Surface a notification to the UI so the user sees the stop even when
		// it came from the command line (plain message, no action).
		l.Broadcast(notify.Notification{Message: msg})
		return notify.CommandResponse{OK: true, Message: msg}
	})

	l.RegisterHandler("forward-list", func(cmd notify.Command) notify.CommandResponse {
		all := mgr.StatusAll()
		data, _ := json.Marshal(all)
		return notify.CommandResponse{OK: true, Data: data}
	})
}

func registerStaticServeHandlers(l *notify.Listener, mgr *staticserve.Manager) {
	l.RegisterHandler("staticserve-start", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			Dir string `json:"dir"`
			New bool   `json:"new"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		entry, created, err := mgr.Create(req.Dir, req.New)
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		msg := staticServeMessage(entry.Dir, entry.Prefix(), created)
		data, _ := json.Marshal(map[string]any{
			"action": "open",
			"payload": map[string]any{
				"type": "staticserve",
				"id":   entry.ID,
				"dir":  entry.Dir,
				"path": "/",
			},
		})
		l.Broadcast(notify.Notification{Message: msg, Data: data})
		return notify.CommandResponse{
			OK:      true,
			ID:      entry.ID,
			Message: msg,
			Data:    mustJSON(map[string]any{"serve": entry.Status(), "created": created}),
		}
	})

	l.RegisterHandler("staticserve-list", func(cmd notify.Command) notify.CommandResponse {
		return notify.CommandResponse{OK: true, Data: mustJSON(map[string]any{"serves": mgr.List()})}
	})

	l.RegisterHandler("staticserve-pause", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		entry, err := mgr.Pause(req.ID)
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		return notify.CommandResponse{OK: true, ID: entry.ID, Data: mustJSON(entry.Status())}
	})

	l.RegisterHandler("staticserve-resume", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		entry, err := mgr.Resume(req.ID)
		if err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		return notify.CommandResponse{OK: true, ID: entry.ID, Data: mustJSON(entry.Status())}
	})

	l.RegisterHandler("staticserve-remove", func(cmd notify.Command) notify.CommandResponse {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(cmd.Payload, &req); err != nil {
			return notify.CommandResponse{OK: false, Error: "invalid payload"}
		}
		if err := mgr.Remove(req.ID); err != nil {
			return notify.CommandResponse{OK: false, Error: err.Error()}
		}
		return notify.CommandResponse{OK: true, ID: req.ID, Message: "Removed " + req.ID, Data: mustJSON(map[string]any{"ok": true})}
	})
}

func mustJSON(v any) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

func registerXDisplayHandlers(l *notify.Listener) {
	l.RegisterHandler("xdisplay-list", func(cmd notify.Command) notify.CommandResponse {
		displays := xdisplay.ListActiveDisplays()
		data, _ := json.Marshal(struct {
			Displays []string `json:"displays"`
		}{Displays: displays})
		return notify.CommandResponse{OK: true, Data: data}
	})
}
