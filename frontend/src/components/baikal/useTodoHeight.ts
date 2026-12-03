import { useCallback, useEffect, useRef, useState } from 'react';
import {
  clampTodoHeight,
  readTodoHeight,
  TODO_HEIGHT_DEFAULT,
  TODO_HEIGHT_KEY,
} from '../../lib/baikalTodo';

/**
 * The TODO drawer's height: 290 px to start (its floor too), dragged from the divider at its
 * bottom edge, remembered per tile.
 *
 * The parent's height is read at drag time rather than observed, because the
 * drawer sits above the tab bar and the terminal — the content area it may
 * occupy is exactly what the drag is taking from.
 */
export interface TodoHeight {
  height: number;
  /** The drawer element whose parent bounds the drag. */
  rootRef: React.RefObject<HTMLDivElement | null>;
  /** Pointer + keyboard handlers for the divider. */
  handleProps: React.HTMLAttributes<HTMLDivElement> & {
    role: 'separator';
    tabIndex: number;
    'aria-orientation': 'horizontal';
    'aria-label': string;
    'aria-valuenow': number;
    'aria-valuemin': number;
    'aria-valuemax': number;
  };
  dragging: boolean;
}

/** Matches TODO_HEIGHT_MIN: a full card plus the strip's chrome. */
const MIN = 290;

function read(): number {
  try {
    return readTodoHeight(window.localStorage.getItem(TODO_HEIGHT_KEY));
  } catch {
    return TODO_HEIGHT_DEFAULT;
  }
}

export function useTodoHeight(ariaLabel: string): TodoHeight {
  const rootRef = useRef<HTMLDivElement | null>(null);
  const [height, setHeight] = useState<number>(read);
  const [dragging, setDragging] = useState(false);

  // Persist on settle: every pointer move would be a localStorage write.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      try {
        window.localStorage.setItem(TODO_HEIGHT_KEY, String(height));
      } catch {
        // Private mode: the split simply does not survive a reload.
      }
    }, 250);
    return () => window.clearTimeout(timer);
  }, [height]);

  /** The content area the drawer may occupy: its parent, not the viewport. */
  const available = useCallback(() => {
    const parent = rootRef.current?.parentElement;
    if (!parent) return window.innerHeight;
    const box = parent.getBoundingClientRect();
    return box.height > 0 ? box.height : window.innerHeight;
  }, []);

  const setFromPointer = useCallback(
    (clientY: number) => {
      const parent = rootRef.current?.parentElement;
      if (!parent) return;
      const box = parent.getBoundingClientRect();
      if (box.height < 1) return;
      setHeight(clampTodoHeight(clientY - box.top, box.height));
    },
    [available],
  );

  const onPointerDown = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      // The divider owns the pointer for the whole drag: the board scrolls
      // under it and must not steal the move events mid-drag.
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
      setDragging(true);
      setFromPointer(event.clientY);
    },
    [setFromPointer],
  );

  const onPointerMove = useCallback(
    (event: React.PointerEvent<HTMLDivElement>) => {
      if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
      setFromPointer(event.clientY);
    },
    [setFromPointer],
  );

  const onPointerUp = useCallback((event: React.PointerEvent<HTMLDivElement>) => {
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
    setDragging(false);
  }, []);

  const onKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      const step = event.shiftKey ? 24 : 8;
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setHeight((current) => clampTodoHeight(current - step, available()));
      } else if (event.key === 'ArrowDown') {
        event.preventDefault();
        setHeight((current) => clampTodoHeight(current + step, available()));
      } else if (event.key === 'Home' || event.key === 'Enter') {
        event.preventDefault();
        setHeight(TODO_HEIGHT_DEFAULT);
      }
    },
    [available],
  );

  return {
    height: Math.max(MIN, height),
    rootRef,
    dragging,
    handleProps: {
      onPointerDown,
      onPointerMove,
      onPointerUp,
      onPointerCancel: onPointerUp,
      onKeyDown,
      role: 'separator',
      tabIndex: 0,
      'aria-orientation': 'horizontal',
      'aria-label': ariaLabel,
      'aria-valuenow': height,
      'aria-valuemin': MIN,
      'aria-valuemax': 1000,
    },
  };
}
