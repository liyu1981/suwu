import { useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useAtomValue } from 'jotai';
import type { Terminal } from '@xterm/xterm';
import { fontFamilyAtom, termThemeAtom, themeToXtermTheme } from '../../store/appearance';
import { FONT_DEFAULT, lineHeightAtom } from '../../store/fonts';
import { useTerminal } from '../hooks/useTerminal';
import { useInputRecorder } from '../hooks/useInputRecorder';
import { fetchToken } from '../../lib/api';
import { chunkInput } from '../../lib/wsChunks';
import { buildPayload } from '../../lib/termInput';
import { isTouchFirst } from '../../lib/mobile';
import { wheelSequence, type SoftWheelDir } from '../../lib/termSoftKeys';
import { Toast } from '../Toast';
import { TermToolbar } from '../term/TermToolbar';
import { SoftInputPanel } from '../term/SoftInputPanel';

/**
 * One herdr-core terminal, attached over `/ws/baikal/attach`.
 *
 * The wire is deliberately small: binary frames are terminal bytes in both
 * directions, text frames are control (`ready`/`close` down, `resize` up). The
 * server owns the core protocol (framed channels, credit, resize) — see
 * pkg/server/baikal.go — so the browser never speaks to core's socket.
 *
 * Unmounting this pane detaches the viewer; the program keeps running. `onDetached`
 * is only for the case where the program itself is gone.
 */
export interface BaikalTermProps {
  terminal: string;
  session?: string;
  observe?: boolean;
  /** Reports the grid, so a shell started next can be created at this size. */
  onSize?: (cols: number, rows: number) => void;
  /** The pane's tile font size, the same one a /term pane would use. */
  fontSize?: number;
  /** Bumped by the parent when the user selects this tab: take the focus. */
  focusToken?: number;
  /**
   * The program ended (the core said `exited`/`killed`), so the tab has nothing
   * left to show. A detach, a takeover by another viewer or a lost line must NOT
   * call this: the tab stays, and the pane reattaches when it can.
   */
  onDetached?: (terminal: string) => void;
  /** The TODO drawer sends a ticket's text through this handle. */
  ref?: React.Ref<BaikalTermHandle>;
  /** Reports which terminal (or none) currently accepts input, so the caller
   *  can tell a stale "ready" from the tab it is looking at. */
  onSendReady?: (terminal: string | null) => void;
}

/** What the panel can ask of an attached terminal. */
export interface BaikalTermHandle {
  /** Paste `text`, then a carriage return when `run` is true. */
  sendText: (text: string, run: boolean) => void;
}

type ConnState = 'connecting' | 'ready' | 'closed';

/**
 * How many lines of the core's scrollback this viewer asks for when it attaches.
 *
 * The panel unmounts a tab's terminal as soon as the tab is not on screen (a
 * hidden xterm keeps parsing and rendering every byte, which is what made a tile
 * with a dozen tabs cost a whole core). The terminal then starts empty, so the
 * attach replays the last lines from the core: switching back shows what the
 * agent did while you were away, without the tile carrying its buffers.
 */
const HISTORY_LINES = 600;

/**
 * Quiet period after the last parsed write that ends the post-replay bottom
 * pin below. Long enough to cover the gaps between the replay's frames, short
 * enough that a user scrolling up right after a reattach is not fought.
 */
const REPLAY_PIN_QUIET_MS = 250;

const encoder = new TextEncoder();

/**
 * Input goes out as a binary frame, never text: the server reads text frames as
 * JSON control (`resize`/`close`), so a keystroke sent as text would be parsed as
 * control and dropped.
 */
function send(ws: WebSocket, data: string) {
  const bytes = encoder.encode(data);
  if (bytes.byteLength > 0) ws.send(bytes);
}

export function BaikalTerm({
  terminal,
  session,
  observe = false,
  onDetached,
  onSize,
  fontSize = FONT_DEFAULT,
  focusToken = 0,
  ref,
  onSendReady,
}: BaikalTermProps) {
  const { t } = useTranslation();
  const fontFamily = useAtomValue(fontFamilyAtom);
  const theme = useAtomValue(termThemeAtom);
  const lineHeight = useAtomValue(lineHeightAtom);

  const [state, setState] = useState<ConnState>('connecting');
  const [selectionMode, setSelectionMode] = useState(false);
  // Phones get the same soft-input panel the shell tile has: a keyboard without
  // arrows, PgUp/PgDn or a reliable Escape cannot drive vim or less. The panel is
  // this tile's, not the shell's, so its height comes out of the terminal above
  // it — xterm refits and the core is told the new grid, exactly as a desktop
  // window resize would.
  const touchFirst = isTouchFirst();
  const [softInputOpen, setSoftInputOpen] = useState(false);
  /**
   * Short-lived feedback (a copy, "snippets not available"). The shell tile
   * shows a toast for this, and a copy confirmation has to look the same in both
   * tiles: the status line is where connection state lives, and a message that
   * borrows it is easy to miss and easy to confuse with a detach.
   */
  const [toastMsg, setToastMsg] = useState<string | null>(null);
  const [reason, setReason] = useState<string>('');
  const [reconnect, setReconnect] = useState(0);
  /** Seconds until the next automatic attach, 0 when none is pending. */
  const [retryIn, setRetryIn] = useState(0);
  const attemptsRef = useRef(0);

  const socketRef = useRef<WebSocket | null>(null);
  const pendingRef = useRef<string[]>([]);
  // The parent re-renders on every snapshot, and both callbacks are often inline
  // arrows there. Holding them in refs keeps the attach effect below from
  // depending on their identity: a new function is not a reason to drop a live
  // stream and dial again (which used to do exactly that, several times a second).
  const onDetachedRef = useRef(onDetached);
  onDetachedRef.current = onDetached;
  const onSizeRef = useRef(onSize);
  onSizeRef.current = onSize;
  // Visibility gates *resizing*, never the attachment: hiding a tab (switching
  // space, or to another tab) must not close the stream and dial again.

  const showToast = useCallback((message: string) => {
    // Re-key the toast so a second copy restarts the animation and the timer.
    setToastMsg(null);
    requestAnimationFrame(() => setToastMsg(message));
  }, []);

  const options = useMemo(
    () => ({
      cursorBlink: true,
      fontSize,
      fontFamily,
      lineHeight,
      // The grid is transparent (the tile paints the background), so the
      // renderer must be told so: with transparency disallowed, xterm's WebGL
      // atlas resolves a reversed cell's *foreground* to the theme background
      // without dropping its alpha — `#00000000` — and the glyph strokes become
      // fully transparent. Pasting into bash/readline draws the paste region in
      // reverse video, which then reads as a blank white block. The shell tile
      // sets this for the same reason.
      allowTransparency: true,
      theme: { ...themeToXtermTheme(theme), background: '#00000000' },
      scrollback: 5000,
    }),
    [fontFamily, fontSize, lineHeight, theme],
  );

  const { containerRef, term, fit, setFontSize, setFontFamily, setLineHeight, setTheme } =
    useTerminal(options);

  // The attached terminal is a shell too: the recorder gives "save this command"
  // something to capture and keeps snippet insertion in the recent list.
  const { getCurrentLine, recordSent } = useInputRecorder(term, { paused: selectionMode });

  // DECCKM is read here for the chord palette and the soft-input arrows: the
  // bytes differ between a shell prompt and an app like vim, and both must see
  // the mode the terminal is in when the button is pressed.
  const applicationCursorKeys = Boolean(term?.modes.applicationCursorKeysMode);

  // A font change changes the grid. Fitting is what turns the new cell size into
  // cols/rows, and the resize handler then tells the core — a shell that was
  // laid out for the old font would otherwise wrap in the wrong places.
  useEffect(() => {
    if (!term) return;
    setFontSize(fontSize);
    // `useTerminal` refuses to fit a container without a box, which is what keeps
    // a hidden tile (the WM uses display:none across spaces) at its own grid.
    fit();
  }, [fit, fontSize, setFontSize, term]);
  useEffect(() => {
    setFontFamily(fontFamily);
  }, [fontFamily, setFontFamily]);
  useEffect(() => {
    setLineHeight(lineHeight);
  }, [lineHeight, setLineHeight]);
  useEffect(() => {
    setTheme({ ...themeToXtermTheme(theme), background: '#00000000' });
  }, [theme, setTheme]);

  // Snippet/text insertion: the same paste semantics as the shell tile —
  // bracketed paste when the program asked for it, then the carriage return.
  const insert = useCallback(
    (request: { text: string; snippetId?: string }, run: boolean) => {
      const ws = socketRef.current;
      if (!ws || ws.readyState !== WebSocket.OPEN) {
        showToast(t('terminal.snippets.notReady'));
        return;
      }
      const payload = buildPayload(request.text, run, Boolean(term?.modes.bracketedPasteMode));
      for (const part of chunkInput(payload)) send(ws, part);
      recordSent(payload);
      term?.focus();
    },
    [recordSent, showToast, t, term],
  );

  // The panel's send action: paste through the same door a snippet uses, so
  // bracketed paste and the optional carriage return behave exactly as they do
  // from the toolbar.
  useImperativeHandle(
    ref,
    () => ({
      sendText: (text: string, run: boolean) => insert({ text }, run),
    }),
    [insert],
  );

  // An observer never accepts input, and a socket that is not ready would drop
  // the bytes: the drawer needs to know before it offers to send.
  useEffect(() => {
    onSendReady?.(state === 'ready' && !observe ? terminal : null);
  }, [state, observe, terminal, onSendReady]);

  // Chords go through xterm so they take the same path as typed keys.
  const sendBytes = useCallback(
    (bytes: string) => {
      term?.input(bytes);
    },
    [term],
  );

  // One wheel notch, exactly as xterm treats a real wheel: to the application
  // when it asked for mouse reporting (a TUI like vim or htop), otherwise into
  // xterm's own scrollback — which is what a plain shell needs.
  const scrollWheel = useCallback(
    (direction: SoftWheelDir) => {
      const active = term;
      if (!active) return;
      if (active.modes.mouseTrackingMode !== 'none') {
        const buffer = active.buffer.active;
        sendBytes(wheelSequence(direction, buffer.cursorX + 1, buffer.cursorY + 1));
        return;
      }
      active.scrollPages(direction === 'up' ? -1 : 1);
    },
    [sendBytes, term],
  );

  const retry = useCallback(() => {
    setReconnect((n) => n + 1);
  }, []);

  // The attach lifecycle. Restarts on terminal change or a reconnect.
  useEffect(() => {
    if (!term) return;
    const current = {
      ws: null as WebSocket | null,
      disposed: false,
      inputReady: false,
      /** Set when the core itself ended the stream (program exited, detached). */
      closedByCore: false,
      timers: [] as number[],
    };
    setState('connecting');
    setReason('');
    setRetryIn(0);

    const connect = async () => {
      const { token } = await fetchToken();
      const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
      const params = new URLSearchParams({
        token,
        terminal,
        cols: String(Math.max(1, term.cols)),
        rows: String(Math.max(1, term.rows)),
        history: String(HISTORY_LINES),
        observe: observe ? '1' : '0',
      });
      if (session) params.set('session', session);
      const ws = new WebSocket(`${proto}//${window.location.host}/ws/baikal/attach?${params}`);
      ws.binaryType = 'arraybuffer';
      current.ws = ws;
      socketRef.current = ws;

      ws.onmessage = (event) => {
        if (current.disposed) return;
        if (typeof event.data === 'string') {
          let msg: { type?: string; reason?: string; cols?: number; rows?: number };
          try {
            msg = JSON.parse(event.data);
          } catch {
            return;
          }
          if (msg.type === 'ready') {
            current.inputReady = true;
            attemptsRef.current = 0;
            // The pane may have been fitted again while the attach handshake ran
            // (the tile's iframe gets its final size after mount); send the
            // current grid so the core is not left at the early, narrow one.
            if (!observe) {
              ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
            }
            setState('ready');
            // Anything typed while the attach was in flight goes now, in order.
            for (const chunk of pendingRef.current) {
              for (const part of chunkInput(chunk)) send(ws, part);
            }
            pendingRef.current = [];
            term.focus();
            return;
          }
          if (msg.type === 'close') {
            current.inputReady = false;
            const why = msg.reason ?? '';
            // A program that exited (or was killed) is gone for good; anything
            // else — a stopped core, a lost holder, another viewer taking the
            // terminal over — is worth reattaching to.
            current.closedByCore = why === 'exited' || why === 'killed';
            setState('closed');
            setReason(why);
            // Only a gone program drops the tab. Removing it for a detach or a
            // takeover is how a tap on a tab used to delete the others: the tab is
            // the user's list of terminals, not the viewer's lifetime.
            if (current.closedByCore) onDetachedRef.current?.(terminal);
            else scheduleRetry(current);
          }
          return;
        }
        term.write(new Uint8Array(event.data as ArrayBuffer));
      };

      ws.onclose = () => {
        if (current.disposed) return;
        current.inputReady = false;
        setState('closed');
        // A lost line (the server, the tunnel, the core restarting) is not the
        // program ending: reattach with backoff, and say so. A CLOSE from core
        // means the program exited or was killed — that tab is gone already.
        if (!current.closedByCore) scheduleRetry(current);
      };

      ws.onerror = () => {
        if (current.disposed) return;
        setState('closed');
        setReason((prev) => prev || t('baikal.wsError'));
      };
    };

    // Reattach after a dropped connection: 2 s, 4 s, 8 s, then every 15 s. The
    // counter lives across attempts so a flapping core cannot turn into a tight
    // reconnect loop.
    const scheduleRetry = (current: { disposed: boolean; timers: number[] }) => {
      if (current.disposed) return;
      const delay = Math.min(2000 * 2 ** Math.min(attemptsRef.current, 3), 15000);
      attemptsRef.current += 1;
      let remaining = Math.round(delay / 1000);
      setRetryIn(remaining);
      const tick = window.setInterval(() => {
        remaining -= 1;
        setRetryIn(Math.max(0, remaining));
      }, 1000);
      const timer = window.setTimeout(() => {
        window.clearInterval(tick);
        setRetryIn(0);
        setReconnect((n) => n + 1);
      }, delay);
      current.timers.push(tick, timer);
    };

    void connect();

    const dataDisposable = term.onData((data) => {
      const ws = current.ws;
      if (!ws || ws.readyState !== WebSocket.OPEN) return;
      if (!current.inputReady) {
        pendingRef.current.push(data);
        return;
      }
      for (const part of chunkInput(data)) send(ws, part);
    });

    const resizeDisposable = term.onResize(({ cols, rows }) => {
      onSizeRef.current?.(cols, rows);
      const ws = current.ws;
      // A hidden pane measures 0×0; resizing the core to that makes the shell
      // redraw its prompt in a one-column terminal.
      if (!ws || ws.readyState !== WebSocket.OPEN || observe) return;
      ws.send(JSON.stringify({ type: 'resize', cols, rows }));
    });

    // The attach replays the core's scrollback as a burst of binary frames, and
    // xterm parses writes asynchronously: if the pane refits mid-stream (the
    // mobile keyboard and `--vvh` settle after the tile comes back) the viewport
    // can settle on a replayed line, and the tab reads as "the last half of the
    // previous screen" until a tap snaps it back. Re-pin the viewport to the
    // cursor while the replay is still arriving; a quiet gap means it is over,
    // and from then on the user's own scrolling is never fought.
    let quietTimer: number | undefined;
    const writeDisposable = term.onWriteParsed(() => {
      if (current.disposed) return;
      term.scrollToBottom();
      window.clearTimeout(quietTimer);
      quietTimer = window.setTimeout(() => writeDisposable.dispose(), REPLAY_PIN_QUIET_MS);
    });

    return () => {
      current.disposed = true;
      window.clearTimeout(quietTimer);
      for (const timer of current.timers) {
        window.clearTimeout(timer);
        window.clearInterval(timer);
      }
      dataDisposable.dispose();
      resizeDisposable.dispose();
      writeDisposable.dispose();
      const ws = current.ws;
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'close' }));
      }
      ws?.close();
      socketRef.current = null;
    };
  }, [term, terminal, session, observe, reconnect, t]);

  useEffect(() => {
    if (term && term.cols > 0 && term.rows > 0) onSizeRef.current?.(term.cols, term.rows);
  }, [term]);

  // Mounting is a request to type in it: the click that selected this tab
  // focused a button, and a terminal you have to click again before typing is not
  // "open". The token covers re-selecting the tab that is already on screen.
  useEffect(() => {
    if (!term) return;
    term.focus();
  }, [term, focusToken]);

  const dot =
    state === 'ready'
      ? 'bg-green-500'
      : state === 'connecting'
        ? 'bg-amber-400 animate-pulse'
        : 'bg-red-500';

  return (
    <div className="relative flex h-full min-h-0 flex-col">
      <div className="min-h-0 flex-1 p-1">
        {/* `baikal-term` hides the scrollbar: the wheel and keyboard reach the
            scrollback, and a full-tile terminal does not need a visible bar. */}
        <div ref={containerRef} className="baikal-term h-full w-full" />
      </div>
      <footer
        className={`flex ${touchFirst ? 'h-9' : 'h-6'} shrink-0 items-center gap-2 border-t border-white/10 bg-black/40 px-2 text-[11px] tracking-wide text-white/50`}
      >
        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${dot}`} />
        <span className="font-mono text-white/60">{terminal}</span>
        {observe && (
          <span className="rounded bg-sky-500/20 px-1 text-sky-300">{t('baikal.observe')}</span>
        )}
        <span className="min-w-0 flex-1 truncate">
          {selectionMode
            ? t('terminal.selectionMode')
            : state === 'ready'
              ? t('baikal.attached')
              : state === 'connecting'
                ? t('baikal.connecting')
                : retryIn > 0
                  ? t('baikal.reconnectingIn', { seconds: retryIn })
                  : reason || t('baikal.detached')}
        </span>
        <TermToolbar
          term={term}
          applicationCursorKeys={applicationCursorKeys}
          sendBytes={sendBytes}
          insert={insert}
          currentLine={getCurrentLine}
          notice={showToast}
          onSelectionModeChange={setSelectionMode}
          refocus={() => term?.focus()}
          softInput={
            touchFirst ? { open: softInputOpen, onToggle: () => setSoftInputOpen((v) => !v) } : null
          }
        />
        {state === 'closed' && (
          <button
            type="button"
            onClick={retry}
            className="rounded px-1.5 py-0.5 text-sky-300 transition hover:bg-white/10 hover:text-sky-200"
          >
            {t('baikal.reconnect')}
          </button>
        )}
      </footer>
      {toastMsg && <Toast message={toastMsg} />}
      {/* Below the status bar, at the tile's bottom edge: growing the row takes
          the height from the terminal, which is what resizes the core's grid. */}
      <SoftInputPanel
        open={softInputOpen}
        enabled={state === 'ready'}
        applicationCursorKeys={applicationCursorKeys}
        onSendText={(text) => insert({ text }, true)}
        onSendKeys={sendBytes}
        onScrollWheel={scrollWheel}
        onCollapse={() => {
          setSoftInputOpen(false);
          term?.focus();
        }}
      />
    </div>
  );
}

/** The terminal instance a pane exposes for tests/debug (xterm is built async). */
export type BaikalTerminalHandle = Terminal;
