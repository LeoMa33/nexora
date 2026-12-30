import { lazy, Suspense } from 'react'
import { create } from 'zustand'
import type { Service } from '../api/client'
import { Icon } from './Icon'

const Terminal = lazy(() => import('./Terminal'))

export type Opened = { key: number; service: string; replica: string; name: string }

type Store = {
  list: Opened[]
  shown: number | undefined
  open: (s: Service, replica: string, label: string) => void
  close: (key: number) => void
  show: (key: number) => void
}

let next = 1

export const useTerminals = create<Store>((set) => ({
  list: [],
  shown: undefined,
  open: (s, replica, name) =>
    set((old) => {
      const key = next++
      return { list: [...old.list, { key, service: s.id, replica, name }], shown: key }
    }),
  close: (key) =>
    set((old) => {
      const list = old.list.filter((t) => t.key !== key)
      return { list, shown: old.shown === key ? list.at(-1)?.key : old.shown }
    }),
  show: (shown) => set({ shown }),
}))

/** Les terminaux ouverts, en bas de l'écran. Ils restent quand on change de page. */
export function Terminals() {
  const { list, shown, show, close } = useTerminals()
  if (list.length === 0) return null
  return (
    <section className="terminals" aria-label="Terminaux">
      <div className="tabs">
        {list.map((t) => (
          <span key={t.key} className={t.key === shown ? 'on' : undefined}>
            <button type="button" aria-pressed={t.key === shown} onClick={() => show(t.key)}>
              {t.name}
            </button>
            <button
              type="button"
              className="icon"
              aria-label={`Fermer le terminal de ${t.name}`}
              onClick={() => close(t.key)}
            >
              <Icon name="close" />
            </button>
          </span>
        ))}
      </div>
      <Suspense fallback={<p className="empty">Ouverture du terminal.</p>}>
        {list.map((t) => (
          <div key={t.key} className="console" hidden={t.key !== shown}>
            <Terminal at={t} shown={t.key === shown} />
          </div>
        ))}
      </Suspense>
    </section>
  )
}
