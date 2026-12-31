# Temporary access for public computers — plan

Status: planned (research complete, no code yet). Builds on the session model
in `docs/AUTH_SESSIONS_PLAN.md` and `pkg/auth/session.go`.

## Problem

Suwu is reached through a Cloudflare tunnel with Google login at the edge
(Cloudflare Access; there is no OAuth code in suwu itself). Behind that, suwu
runs its own login: password → `/api/token` → a per-device session. The
sessions are shaped for trusted personal devices:

| Fact | Where |
| --- | --- |
| Idle expiry is 24 h and **slides** on every authenticated request | `auth.SessionIdleTTL`, `Session.renew` |
| Absolute cap is 30 days | `auth.SessionHardTTL` |
| Registry is capped at 32, least-recently-used evicted | `auth.MaxSessions`, `Registry.Add` |
| Sessions persist across restarts, keyed to the password hash | `pkg/auth/store.go` |
| Token cookie is a browser-session cookie (no `Max-Age`) | `frontend/src/lib/api.ts` `setTokenCookie` |
| Password is kept in memory only | `lib/auth.ts` |
| Device list with per-session revoke and "revoke others" | `/api/sessions`, `SessionsPanel.tsx` |

That is convenient for one owner with several devices. It is the wrong shape
for transient use: every login mints a full 24 h session, there is no
short-lived credential, and there is no guest/read-only role. Handing the
password to a public computer is obviously bad; there is no better option
today.

## Goals

1. A credential that can be handed to an untrusted machine, **expires on a
   fixed short clock**, and cannot be slid forward by activity.
2. It must be **visible and one-click revocable** from the owner's device.
3. The owner's own 24 h convenience must be unchanged.

## Non-goals

- A guest/read-only role (the correct long-term answer for "let someone else
  use suwu", but a large permission project across terminal/files/WebSocket —
  deferred, see §Alternatives).
- Changing the Cloudflare Access topology beyond what §CF prerequisite
  describes — that part is an operator decision, not a code change.
- Multi-use codes, scheduled passes, per-feature scoping.

## What already helps (no code)

- The token cookie is a browser-session cookie: closing the browser drops it
  from the machine. Do not rely on it — the server-side session lives up to
  24 h idle, and the cookie value can be copied (devtools, session restore)
  before that.
- The Sessions panel lists every device (labelled from the User-Agent) with a
  revoke button: kill a public machine's session the moment you are done.
- The session store records which password hash sessions were issued under
  (`pkg/auth/store.go`): **changing the password invalidates all stored
  sessions** on next load. Nuclear option, verified.

## Design: temporary passes

### Model

A *temp pass* is a session with a different lifecycle, minted by an
authenticated device and redeemed on the guest machine:

1. **Mint** — the owner clicks "New temp pass" in the Sessions panel. The
   server mints a session with:
   - a **hard expiry** (proposed: 60 min, fixed at mint time — no sliding),
   - a `Temp` flag on `Session` (new field; persisted),
   - a server-generated label ("Temp pass · minted 14:02"), not the UA label.
   The mint response carries the pass **code** — the session token itself
   (`suwu1.<sid>.<secret>`, 32 bytes of entropy). No separate code registry:
   the secret half *is* the credential, shown once and copyable.
2. **Redeem** — the guest machine opens the login dialog and uses an "Access
   code" field instead of the password. `POST /api/token/exchange {code}`
   validates it (known session, secret matches, not expired, not used) and
   **consumes it**: the pass session is removed from the registry and a *new*
   temp session is minted for the guest device with the **same remaining
   hard expiry**. Single use stops the code being forwarded; the guest's
   browser-session cookie then carries them for the rest of the window.
3. **Die** — the guest session never slides (`Validate` skips `renew` for
   `Temp` sessions) and dies at the hard expiry whether used or not. It sits
   in the device list the whole time with a temp badge and a revoke button;
   revoking ends it immediately.

### Why exchange-and-consume rather than adoption

Adoption (the guest binds to the owner's pass session directly) shares one
session between two devices: one revoke kills both, the label is ambiguous,
and the code is live on two machines at once. Exchange keeps the device list
honest ("Temp pass · redeemed on <UA>"), keeps the owner's own session
untouched, and makes single-use enforceable. The cost is one extra session
mint — trivial.

### Changes

- `pkg/auth/session.go`: `Temp bool` on `Session`; `NewTempSession(ttl, now)`;
  `Registry.Validate` skips `renew` for temp sessions; exchange support
  (consume + mint-remaining). `used` persisted in `store.go`'s `storedSession`
  so a restart mid-window does not resurrect a consumed code.
- `pkg/server`: `POST /api/sessions/temp` (authenticated, mints, returns the
  code once); `POST /api/token/exchange` (unauthenticated, **under the same
  rate-limit budget as `/api/token`** — `tokenLimit` in `server.go`); temp
  sessions flow through the existing `/api/sessions` list/revoke with the
  `Temp` flag exposed.
- Eviction guard: `Registry.evictLocked` must not evict a non-temp session to
  make room for a temp one (with the 32-cap and LRU, a burst of temp passes
  could otherwise push out the owner's own devices). Prefer: refuse the mint
  when the registry is full of non-temp sessions, or evict the oldest *temp*
  first.
- Cap on concurrent temp passes (proposed: 4) — beyond that the mint is
  refused; bounds sprawl and registry pressure.
- Frontend: "New temp pass" button in `SessionsPanel` → modal showing the code
  (copy button) + "expires in 60 minutes · single use · grants full access
  until HH:MM" — the warning is deliberate: a temp pass is **full access**
  while it lives. Login dialog gains the collapsible "Access code" field.
  i18n keys insertion-only (en + zh).

### Edge cases

- **Code shown once**: if the owner loses it (closed the modal), revoke the
  unused pass and mint another. The list always shows the unused pass.
- **Guest loses the cookie mid-window** (new tab is fine — same browser; a
  cleared cookie or private window is not): the code is already consumed, so
  they need a fresh pass. Acceptable; note it in the modal.
- **Restart mid-window**: temp sessions and the `used` flag persist with the
  registry, so a redeploy does not sign the guest out or resurrect a code.
- **Clock**: hard expiry is server wall time; no client clock involved.
- **Mint while offline from the guest**: the code simply waits (until expiry);
  minting early is the intended flow.

## CF prerequisite (operator decision, blocks guest reachability)

Cloudflare Access gates the tunnel *before* suwu sees the request: today a
guest machine cannot even reach suwu's login page without Google credentials.
A temp pass is only usable through a path that does not require Google.
Options:

1. **Dedicated guest hostname (recommended)** — e.g. `suwu-guest.example.com`
   through the same tunnel to the same suwu server, with no Access app (or an
   allow policy) on that hostname, so suwu's own auth is the only gate.
   Trade-off: suwu's login page is exposed to the open internet — mitigated by
   the existing `/api/token` rate limit, high-entropy codes, and the fact that
   normal login still needs the password. The owner keeps their Google-gated
   hostname unchanged.
2. **Cloudflare one-time PIN / alternate IdP** on the existing app, if the
   plan supports it — check the Zero Trust dashboard; availability and UX
   (guest needs an email inbox) vary.
3. **Session-duration tuning** in the Access app — a blunt instrument: it
   applies to every visitor of that hostname and hurts the owner's own
   convenience. Not recommended alone.

The suwu-side design above is unchanged by which option is chosen.

## Alternatives considered

- **Read-only/guest role** — the right tool if the goal is "let a colleague
  poke around" rather than "I need a computer that isn't mine". Much larger
  scope (permissions across terminal, files, WebSocket); deferred.
- **Time-based password / shared secret** — no per-device visibility, no
  revocation, no audit; strictly worse than a pass session on every axis.
- **Token-in-URL links** (`?token=…`) — leaks via history, referrer, and
  shoulder-surfing; the typed/pasted code field avoids it.

## Testing

- Unit: temp session does not slide on `Validate`; hard expiry enforced;
  exchange consumes (second exchange 4xx); expired code rejected; unknown
  code rejected (same answer as wrong secret — no enumeration); eviction guard
  refuses to drop non-temp sessions; cap enforced.
- Persistence: consumed `used` flag and an unused pass survive a registry
  reload.
- End-to-end: mint → exchange on a second "device" → use → revoke from the
  Sessions panel → 401.
- Manual: the modal's warning text and countdown; i18n en/zh.

## Rollout

- **P0** — suwu-side: `Temp` flag, mint/exchange endpoints, eviction guard,
  Sessions panel button + login-dialog code field. (Usable immediately once a
  CF path exists.)
- **P1** — guest hostname documentation/automation in the deploy notes;
  optional mint-time TTL choice (30/60 min).
- **Deferred** — read-only role; multi-use codes; scheduled passes.