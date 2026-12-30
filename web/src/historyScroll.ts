import type {VirtualItem} from '@tanstack/react-virtual'

// An overscanned thumbnail can shrink before it decodes, then grow again.
// Account for both transitions even on upward scroll. Skipping the shrink
// but compensating the next remount can undo every small wheel movement.
export function anchorHistoryResize(row:VirtualItem, _delta:number, list:{scrollOffset:number|null}) {
  const offset=list.scrollOffset
  return offset!==null && offset>0 && row.end<=offset
}
