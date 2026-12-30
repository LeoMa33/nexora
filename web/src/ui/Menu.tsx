import { type MouseEvent, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { create } from 'zustand'

export type Item = { label: string; run: () => void; danger?: boolean }
type Opened = { x: number; y: number; title: string; sub?: string; groups: Item[][]; back: HTMLElement | null }

const useMenu = create<{ menu?: Opened }>(() => ({}))
const close = () => {
  const back = useMenu.getState().menu?.back
  useMenu.setState({ menu: undefined })
  back?.focus()
}

/** Ouvre le menu du clic droit. La touche Menu du clavier et Maj F10 y mènent aussi. */
export function openMenu(e: MouseEvent, title: string, sub: string, groups: (Item | false | undefined)[][]) {
  e.preventDefault()
  e.stopPropagation()
  const box = e.target instanceof Element ? e.target.getBoundingClientRect() : undefined
  // Au clavier, certains navigateurs ne donnent pas de position.
  const placed = e.clientX || e.clientY ? { x: e.clientX, y: e.clientY } : { x: box?.left ?? 0, y: box?.bottom ?? 0 }
  useMenu.setState({
    menu: {
      ...placed,
      title,
      sub,
      groups: groups.map((g) => g.filter((x) => !!x)).filter((g) => g.length > 0),
      back: e.target instanceof HTMLElement ? e.target.closest('button, a') : null,
    },
  })
}

export function ContextMenu() {
  const menu = useMenu((s) => s.menu)
  const box = useRef<HTMLDivElement>(null)
  const [at, setAt] = useState({ x: 0, y: 0 })
  useLayoutEffect(() => {
    const el = box.current
    if (!menu || !el) return
    // Le menu reste dans l'écran.
    setAt({
      x: Math.max(6, Math.min(menu.x, window.innerWidth - el.offsetWidth - 6)),
      y: Math.max(6, Math.min(menu.y, window.innerHeight - el.offsetHeight - 6)),
    })
    el.querySelector('button')?.focus({ preventScroll: true })
  }, [menu])
  useEffect(() => {
    if (!menu) return
    const outside = (e: Event) => {
      if (!(e.target instanceof Node && box.current?.contains(e.target))) useMenu.setState({ menu: undefined })
    }
    const key = (e: KeyboardEvent) => {
      if (e.key === 'Escape' || e.key === 'Tab') {
        e.preventDefault()
        e.stopPropagation()
        return close()
      }
      if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
      e.preventDefault()
      const all = [...(box.current?.querySelectorAll('button') ?? [])]
      const i = all.indexOf(document.activeElement as HTMLButtonElement)
      all[(i + (e.key === 'ArrowDown' ? 1 : -1) + all.length) % all.length]?.focus()
    }
    window.addEventListener('pointerdown', outside, true)
    window.addEventListener('wheel', outside, true)
    window.addEventListener('blur', outside)
    window.addEventListener('keydown', key, true)
    return () => {
      window.removeEventListener('pointerdown', outside, true)
      window.removeEventListener('wheel', outside, true)
      window.removeEventListener('blur', outside)
      window.removeEventListener('keydown', key, true)
    }
  }, [menu])
  if (!menu) return null
  return (
    <div
      ref={box}
      className="menu"
      role="menu"
      aria-label={menu.title}
      style={{ left: at.x, top: at.y }}
      onContextMenu={(e) => e.preventDefault()}
    >
      <p>
        <b>{menu.title}</b>
        {menu.sub && <span>{menu.sub}</span>}
      </p>
      {menu.groups.map((g) => (
        // biome-ignore lint/a11y/useSemanticElements: un fieldset n'a pas sa place dans un menu
        <div key={g[0]?.label} role="group">
          {g.map((item) => (
            <button
              key={item.label}
              type="button"
              role="menuitem"
              className={item.danger ? 'bad' : undefined}
              onClick={() => {
                close()
                item.run()
              }}
            >
              {item.label}
            </button>
          ))}
        </div>
      ))}
    </div>
  )
}
