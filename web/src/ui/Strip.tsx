import { Fragment, useEffect, useRef, useState } from 'react'
import { Icon } from './Icon'
import { Dot } from './parts'

/** `family` range les éléments sous un même titre. Sans couleur, l'élément est un cadre de la carte. */
type Item = { id: string; name: string; family: string; count: number; color?: string; title: string }

/** Une liste sur une seule ligne, qui défile et se filtre. */
export function Strip({
  items,
  selected,
  label,
  onPick,
}: {
  items: Item[]
  selected: string | undefined
  label: string
  onPick: (id?: string) => void
}) {
  const row = useRef<HTMLDivElement>(null)
  const [search, setSearch] = useState('')
  const [more, setMore] = useState({ left: false, right: false })
  const shown = items.filter((x) => x.name.toLowerCase().includes(search.trim().toLowerCase()))
  const names = shown.map((x) => x.id).join()

  useEffect(() => {
    const el = row.current
    if (!el || names === undefined) return
    const look = () => setMore({ left: el.scrollLeft > 2, right: el.scrollLeft + el.clientWidth < el.scrollWidth - 2 })
    // La molette fait défiler la ligne, sauf si le geste est déjà horizontal.
    const wheel = (e: WheelEvent) => {
      if (Math.abs(e.deltaX) >= Math.abs(e.deltaY) || el.scrollWidth <= el.clientWidth) return
      e.preventDefault()
      el.scrollLeft += e.deltaY
    }
    const size = new ResizeObserver(look)
    size.observe(el)
    look()
    el.addEventListener('scroll', look, { passive: true })
    el.addEventListener('wheel', wheel, { passive: false })
    return () => {
      size.disconnect()
      el.removeEventListener('scroll', look)
      el.removeEventListener('wheel', wheel)
    }
  }, [names])

  useEffect(() => {
    // Un réseau choisi sur la carte doit être visible dans la ligne.
    if (selected)
      row.current?.querySelector('[aria-pressed="true"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [selected])

  const move = (way: 1 | -1) => row.current?.scrollBy({ left: way * row.current.clientWidth * 0.8, behavior: 'smooth' })
  const arrow = (way: 1 | -1, on: boolean) => (
    <button
      type="button"
      className={`icon ${way < 0 ? 'back' : 'next'}`}
      aria-label={way < 0 ? 'Voir les précédents' : 'Voir les suivants'}
      disabled={!on}
      onClick={() => move(way)}
    >
      <Icon name="chevron" />
    </button>
  )
  return (
    <div className="strip">
      <input
        type="search"
        aria-label={label}
        placeholder={label}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && shown[0]) onPick(shown[0].id)
        }}
      />
      {(more.left || more.right) && arrow(-1, more.left)}
      <div className="groups" ref={row}>
        {shown.map((x, i) => (
          <Fragment key={x.id}>
            {x.family !== shown[i - 1]?.family && <b>{x.family}</b>}
            <button
              type="button"
              aria-pressed={selected === x.id}
              title={x.title}
              onClick={() => onPick(selected === x.id ? undefined : x.id)}
            >
              {x.color ? <Dot color={x.color} /> : <i className="square" />} {x.name}{' '}
              <span className="mute">{x.count}</span>
            </button>
          </Fragment>
        ))}
        {shown.length === 0 && <span className="mute">Aucun résultat</span>}
      </div>
      {(more.left || more.right) && arrow(1, more.right)}
    </div>
  )
}
