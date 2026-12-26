import { useState, type KeyboardEvent, type PointerEvent } from 'react'

export function useReorder(kind: string, onMove: (from: number, to: number) => void, label: (name: string) => string) {
  const [drag, setDrag] = useState<{ from: number; to: number } | null>(null)
  return {
    row: (index: number) => ({
      'data-reorder': `${kind}:${index}`,
      'data-dragging': drag?.from === index || undefined,
      'data-target': (drag && drag.from !== drag.to && drag.to === index) || undefined,
    }),
    handle: (index: number, name: string) => ({
      'aria-label': label(name),
      onPointerDown: (event: PointerEvent) => {
        if (event.button !== 0) return
        event.preventDefault()
        let to = index
        setDrag({ from: index, to })
        const moveTo = (next: globalThis.PointerEvent) => {
          const value = document.elementFromPoint(next.clientX, next.clientY)
            ?.closest(`[data-reorder^="${CSS.escape(kind)}:"]`)
            ?.getAttribute('data-reorder')
          if (!value) return
          to = Number(value.slice(kind.length + 1))
          setDrag({ from: index, to })
        }
        const finish = (next: globalThis.PointerEvent) => {
          window.removeEventListener('pointermove', moveTo)
          window.removeEventListener('pointerup', finish)
          window.removeEventListener('pointercancel', finish)
          setDrag(null)
          if (next.type === 'pointerup' && to !== index) onMove(index, to)
        }
        window.addEventListener('pointermove', moveTo)
        window.addEventListener('pointerup', finish)
        window.addEventListener('pointercancel', finish)
      },
      onKeyDown: (event: KeyboardEvent) => {
        const step = event.key === 'ArrowUp' ? -1 : event.key === 'ArrowDown' ? 1 : 0
        if (!step) return
        event.preventDefault()
        onMove(index, index + step)
      },
    }),
  }
}
