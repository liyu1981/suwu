// Package lsp carries the language-server catalog the Code Explorer installs
// from: one entry per server Suwu can run (rust-analyzer, ty, tsrs, rs-gopls,
// zls), with the pinned per-platform download URL and sha256 for each.
//
// The catalog is deliberately separate from tools/catalog.json: language
// servers are not tools. They are never placed on PATH or in ~/.suwu/bin —
// they install under ~/.suwu/lib/lsp/<name>/ and Suwu launches them by their
// recorded path (docs/code_explorer_lsp_support_plan.md §4a).
//
// The file is embedded like the tools catalog so an offline server can still
// show the list and the release builders and a running server never disagree
// about what it is.
package lsp

import _ "embed"

// Builtin is the catalog this build was made with.
//
//go:embed catalog.json
var Builtin []byte
