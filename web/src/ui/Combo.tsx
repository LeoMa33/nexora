import { useId, useRef, useState } from 'react'

const MOST = 200

/** Un champ libre avec des propositions, filtrées pendant la saisie. */
export function Combo({
  label,
  hidden,
  hint,
  value,
  onChange,
  options,
  onOpen,
  note,
  ...input
}: {
  label: string
  hidden?: boolean
  hint?: string
  value: string
  onChange: (v: string) => void
  options: string[]
  onOpen?: () => void
  note?: string
} & Omit<React.ComponentProps<'input'>, 'value' | 'onChange' | 'hidden'>) {
  const id = useId()
  const [open, setOpen] = useState(false)
  const [typed, setTyped] = useState(false)
  const [at, setAt] = useState(-1)
  const list = useRef<HTMLDivElement>(null)
  // À l'ouverture tout est proposé : la valeur en place ne filtre pas.
  const words = typed ? value.toLowerCase().split(/\s+/).filter(Boolean) : []
  const all = options.filter((o) => words.every((w) => o.toLowerCase().includes(w)))
  const shown = all.slice(0, MOST)
  const show = () => {
    if (open) return
    setOpen(true)
    setTyped(false)
    setAt(-1)
    onOpen?.()
  }
  const pick = (v: string) => {
    onChange(v)
    setOpen(false)
  }
  const move = (to: number) => {
    const next = Math.max(0, Math.min(shown.length - 1, to))
    setAt(next)
    list.current?.children[next]?.scrollIntoView({ block: 'nearest' })
  }
  return (
    <div className="field combo">
      {!hidden && <label htmlFor={id}>{label}</label>}
      <input
        {...input}
        id={id}
        role="combobox"
        aria-label={hidden ? label : undefined}
        aria-expanded={open}
        aria-controls={`${id}-l`}
        aria-activedescendant={open && at >= 0 ? `${id}-${at}` : undefined}
        autoComplete="off"
        spellCheck={false}
        value={value}
        onFocus={show}
        onClick={show}
        onBlur={() => setOpen(false)}
        onChange={(e) => {
          show()
          setTyped(true)
          setAt(-1)
          onChange(e.target.value)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            show()
            move(at + (e.key === 'ArrowDown' ? 1 : -1))
          } else if (e.key === 'Enter' && open && shown[at]) {
            e.preventDefault()
            pick(shown[at])
          } else if (e.key === 'Escape' && open) {
            e.preventDefault()
            setOpen(false)
          }
        }}
      />
      {hint && <span>{hint}</span>}
      {open && (shown.length > 0 || note) && (
        <div className="options">
          <div role="listbox" id={`${id}-l`} aria-label={label} ref={list}>
            {shown.map((o, i) => (
              <div
                key={o}
                id={`${id}-${i}`}
                role="option"
                tabIndex={-1}
                aria-selected={o === value}
                className={i === at ? 'at' : undefined}
                // Avant que le champ ne perde le focus.
                onPointerDown={(e) => {
                  e.preventDefault()
                  pick(o)
                }}
              >
                {o}
              </div>
            ))}
          </div>
          {note && <p className="mute small">{note}</p>}
          {all.length > MOST && <p className="mute small">{all.length - MOST} de plus. Écrivez pour affiner.</p>}
        </div>
      )}
    </div>
  )
}
