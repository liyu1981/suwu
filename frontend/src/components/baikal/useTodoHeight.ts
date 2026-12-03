import { useCallback, useEffect, useRef, useState } from 'react';
import {
  clampTodoHeight,
  readTodoHeight,
  todoHeightFloor,
  TODO_HEIGHT_DEFAULT,
  TODO_HEIGHT_KEY,
} from '../../lib/baikalTodo';

/**
 * The TODO drawer's height: 290 px to start, dragged from the divider at its
 * bottom edge, remembered per tile.
 *
 * The floor follows the strip's chrome (`chrome`, the measured height of the
 * header and the conflict banner) rather than a fixed number: the header is one
 * line on a wide tile and wraps on a narrow one, so only the caller knows how
 * much room is left for a card. Whatever the chrome measures, the floor is what
 * lets a full 224 px card fit with no scrollbar — on desktop and on a phone.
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

function read(): number {
  try {
    return readTodoHeight(window.localStorage.getItem(TODO_HEIGHT_KEY));
  } catch {
    return TODO_HEIGHT_DEFAULT;
  }
}

export function useTodoHeight(ariaLabel: string, chrome = 0): TodoHeight {
  const rootRef = useRef<HTMLDivElement | null>(null);
  const [height, setHeight] = useState<number>(read);
  const [dragging, setDragging] = useState(false);
  const floor = todoHeightFloor(chrome);

  // The chrome is measured after the first paint, so a stored 290 can be below
  // the real floor for a frame; lift it rather than flashing a clipped card.
  useEffect(() => {
    setHeight((current) => (current >= floor ? current : floor));
  }, [floor]);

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
      setHeight(clampTodoHeight(clientY - box.top, box.height, chrome));
    },
    [available, chrome],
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
        setHeight((current) => clampTodoHeight(current - step, available(), chrome));
      } else if (event.key === 'ArrowDown') {
        event.preventDefault();
        setHeight((current) => clampTodoHeight(current + step, available(), chrome));
      } else if (event.key === 'Home' || event.key === 'Enter') {
        event.preventDefault();
        // Reset, but never below the floor: a default that clips a card would
        // defeat the reason the floor exists.
        setHeight(clampTodoHeight(TODO_HEIGHT_DEFAULT, available(), chrome));
      }
    },
    [available, chrome],
  );

  return {
    height: Math.max(floor, height),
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
      'aria-valuenow': Math.max(floor, height),
      'aria-valuemin': floor,
      'aria-valuemax': 1000,
    },
  };
}
