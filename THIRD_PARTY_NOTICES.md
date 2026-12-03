# Third-party notices

Components whose licence or attribution Suwu ships with its binaries. Each entry
names the component, where it lives in this repository, its licence, and its
upstream attribution. Licence texts are kept next to the component, not here.

---

## lutez

- **Component:** lutez — a CommonMark/GFM parser, used to read task-list items
  out of `TODO.md` (see `docs/BAIKAL_TODO_PLAN.md`).
- **Location:** `pkg/todomd/lutez/` (`lutez.wasm`, `LICENSE`, `NOTICE`,
  `VERSION`, `lock.json`)
- **Upstream:** https://github.com/liyu1981/lutez
- **Version:** release `v0.3.1` (library reports `0.3.0`); see `lock.json` for
  the pinned asset and SHA-256.
- **Licence:** Mulan Permissive Software License, Version 2 (Mulan PSL v2) —
  full text in `pkg/todomd/lutez/LICENSE`.

lutez is a derived work of **Lute** (https://github.com/88250/lute), Copyright
(c) 2019-present b3log.org, also licensed under Mulan PSL v2. The upstream
revision ported is v1.7.8 (`56b87cda10fb394981849aa8de19b8491aea62b4`). The full
derivation and the list of reimplemented upstream files are in
`pkg/todomd/lutez/NOTICE`.
