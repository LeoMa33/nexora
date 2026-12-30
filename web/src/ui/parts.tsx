import { type FormEvent, type MouseEvent, type ReactNode, useEffect, useId, useRef, useState } from 'react'
import type { Service } from '../api/client'
import { useLogos } from '../lib/chosen'
import { STATES } from '../lib/infra'
import { initials, logoFor, special } from '../lib/logos'
import { Icon } from './Icon'

/** Le logo du logiciel, ou les initiales du service quand il est inconnu. */
export function ServiceLogo({ service, size }: { service: Service; size: number }) {
  const chosen = useLogos().data?.[service.name]
  const url = logoFor(service.image)
  // Un logo choisi se pose sur la même tuile que les autres.
  if (chosen)
    return (
      <span className="tile" style={{ width: size, height: size }}>
        <img src={special('vide')} width={size} height={size} alt="" draggable={false} />
        <img className="own" src={chosen} alt="" draggable={false} />
      </span>
    )
  return (
    <span className="tile" style={{ width: size, height: size }}>
      <img src={url ?? special('vide')} width={size} height={size} alt="" draggable={false} />
      {!url && <span style={{ fontSize: size * 0.27 }}>{initials(service.shortName)}</span>}
    </span>
  )
}

export function StateText({ service }: { service: Service }) {
  const s = STATES[service.state]
  return <span className={`state ${s.tone}`}>{s.label}</span>
}

export const Dot = ({ color }: { color: string }) => <i className="dot" style={{ background: color }} />

export function Page({
  title,
  intro,
  children,
  aside,
}: {
  title: string
  intro: string
  children: ReactNode
  aside?: ReactNode
}) {
  return (
    <div className="page">
      <header>
        <div>
          <h1>{title}</h1>
          <p>{intro}</p>
        </div>
        {aside}
      </header>
      {children}
    </div>
  )
}

export type Column<T> = { label: string; width?: string; cell: (row: T) => ReactNode }

export function Table<T>({
  rows,
  columns,
  id,
  empty,
  onMenu,
}: {
  rows: T[]
  columns: Column<T>[]
  id: (row: T) => string
  empty: string
  /** Clic droit sur une ligne. */
  onMenu?: (e: MouseEvent, row: T) => void
}) {
  if (rows.length === 0) return <p className="empty">{empty}</p>
  return (
    <div className="table">
      <table>
        <thead>
          <tr>
            {columns.map((c) => (
              <th key={c.label} scope="col" style={{ width: c.width }}>
                {c.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={id(r)} onContextMenu={onMenu && ((e) => onMenu(e, r))}>
              {columns.map((c) => (
                <td key={c.label}>{c.cell(r)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function Field({ label, hint, ...input }: { label: string; hint?: string } & React.ComponentProps<'input'>) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <input id={id} aria-describedby={hint ? `${id}-h` : undefined} {...input} />
      {hint && <span id={`${id}-h`}>{hint}</span>}
    </div>
  )
}

export function Copy({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    await navigator.clipboard.writeText(text)
    setCopied(true)
    setTimeout(() => setCopied(false), 2000)
  }
  return (
    <button type="button" className="btn small" onClick={() => copy().catch(() => {})}>
      {copied ? 'Copié' : label}
    </button>
  )
}

export const Failure = ({ children }: { children: ReactNode }) =>
  children ? (
    <p className="failure" role="alert">
      {children}
    </p>
  ) : null

export function Dialog({
  title,
  onClose,
  onSubmit,
  children,
  actions,
  cancel = 'Annuler',
  wide,
}: {
  title: string
  onClose: () => void
  onSubmit: () => void
  children: ReactNode
  actions: ReactNode
  cancel?: string
  wide?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    ref.current?.showModal()
  }, [])
  const submit = (e: FormEvent) => {
    e.preventDefault()
    // Une fenêtre ouverte depuis un formulaire ne l'envoie pas avec elle.
    e.stopPropagation()
    onSubmit()
  }
  return (
    <dialog ref={ref} className={wide ? 'wide' : undefined} onClose={onClose} aria-label={title}>
      <form onSubmit={submit}>
        <header>
          <h2>{title}</h2>
          <button type="button" className="icon" aria-label="Fermer" onClick={onClose}>
            <Icon name="close" />
          </button>
        </header>
        <div className="body">{children}</div>
        <footer>
          <button type="button" className="btn" onClick={onClose}>
            {cancel}
          </button>
          {actions}
        </footer>
      </form>
    </dialog>
  )
}

/** Petite courbe de tendance. Le maximum sert d'échelle, avec un plancher pour ne pas grossir le bruit. */
export function Spark({ values, floor, label }: { values: number[]; floor: number; label: string }) {
  if (values.length < 2) return <p className="mute small">La courbe se remplit.</p>
  const top = Math.max(floor, ...values)
  const pts = values.map(
    (v, i) => `${((i / (values.length - 1)) * 200).toFixed(1)} ${(42 - (v / top) * 38).toFixed(1)}`,
  )
  return (
    <svg className="spark" viewBox="0 0 200 44" preserveAspectRatio="none" role="img" aria-label={label}>
      <path d={`M0 44L${pts.join('L')}L200 44Z`} fill="#5CC3F2" fillOpacity=".1" />
      <path
        d={`M${pts.join('L')}`}
        fill="none"
        stroke="#5CC3F2"
        strokeWidth="1.8"
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  )
}
