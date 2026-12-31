import { getRouteApi, Link } from '@tanstack/react-router'
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { LogLine, Service, View } from '../api/client'
import { useLive } from '../api/live'
import { known, plural, time } from '../lib/format'
import { everyone } from '../lib/infra'
import { levelOf } from '../lib/logs'
import { Page } from '../ui/parts'

const route = getRouteApi('/app/logs')
const KEEP = 3000
const ALL = 'tous'
const LEVELS = [
  ['all', 'Tout'],
  ['warn', 'Alertes'],
  ['error', 'Erreurs'],
] as const
type Line = LogLine & { key: number }

export function useLogs(service: string | undefined, tail = 400) {
  const [lines, setLines] = useState<Line[]>([])
  const [status, setStatus] = useState<'attente' | 'ouvert' | string>('attente')
  useEffect(() => {
    setLines([])
    setStatus('attente')
    if (!service) return
    let key = 0
    const source = new EventSource(`/api/services/${service}/logs?tail=${tail}`)
    // Après une coupure, le serveur renvoie les dernières lignes : repartir de zéro évite les doublons.
    source.addEventListener('open', () => {
      setLines([])
      setStatus('ouvert')
    })
    source.addEventListener('lines', (e) => {
      const batch = (JSON.parse(e.data) as LogLine[]).map((l) => ({ ...l, key: key++ }))
      setLines((old) => [...old, ...batch].slice(-KEEP))
    })
    source.addEventListener('end', (e) => {
      setStatus(JSON.parse(e.data))
      source.close()
    })
    source.onerror = () => setStatus('attente')
    return () => source.close()
  }, [service, tail])
  return { lines, status }
}

export function Logs() {
  const view = useLive((s) => s.view)
  const { service } = route.useSearch()
  if (!view) return null
  const current = everyone(view).find((s) => s.id === service)
  return <Reader view={view} service={service === ALL ? ALL : current?.id} />
}

function Reader({ view, service }: { view: View; service: string | undefined }) {
  const navigate = route.useNavigate()
  const { lines, status } = useLogs(service)
  const [search, setSearch] = useState('')
  const [level, setLevel] = useState<(typeof LEVELS)[number][0]>('all')
  const [follow, setFollow] = useState(true)
  const list = useRef<HTMLDivElement>(null)
  const tasks = useMemo(
    () => new Map(everyone(view).flatMap((s) => s.tasks.map((t) => [t.id, { slot: t.slot, service: s }] as const))),
    [view],
  )
  const all = service === ALL
  const several = (everyone(view).find((s) => s.id === service)?.desired ?? 1) > 1

  const shown = useMemo(() => {
    const q = search.trim().toLowerCase()
    // Les réplicas arrivent dans le désordre : trier par date.
    return lines
      .filter((l) => {
        const found = level === 'all' ? '' : levelOf(l.text)
        return (level === 'all' || found === 'error' || found === level) && (!q || l.text.toLowerCase().includes(q))
      })
      .sort((a, b) => (a.at === b.at ? a.key - b.key : a.at < b.at ? -1 : 1))
  }, [lines, search, level])

  // En pause, les nouvelles lignes attendent sans déplacer la lecture.
  const [frozen, setFrozen] = useState<typeof shown>()
  useEffect(() => setFrozen((old) => (follow ? undefined : (old ?? shown))), [follow, shown])
  useEffect(() => setFrozen(undefined), [search, level, service])
  const visible = follow ? shown : (frozen ?? shown)

  useLayoutEffect(() => {
    if (follow && list.current) list.current.scrollTop = list.current.scrollHeight
  }, [shown, follow])

  return (
    <Page
      title="Logs"
      intro={
        all
          ? 'Les 20 dernières lignes de chaque service en marche, puis la suite en direct.'
          : 'Les 400 dernières lignes d’un service, puis la suite en direct.'
      }
    >
      <div className="tools">
        <select
          aria-label="Service"
          value={service ?? ''}
          onChange={(e) => navigate({ search: { service: e.target.value || undefined } })}
        >
          <option value="">Choisir un service</option>
          <option value={ALL}>Tous les services</option>
          {everyone(view).map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
        <input
          type="search"
          aria-label="Filtrer les lignes"
          placeholder="Filtrer les lignes"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <fieldset className="seg" aria-label="Niveau">
          {LEVELS.map(([id, label]) => (
            <button key={id} type="button" aria-pressed={level === id} onClick={() => setLevel(id)}>
              {label}
            </button>
          ))}
        </fieldset>
        <button type="button" className="btn small" disabled={!service} onClick={() => setFollow(!follow)}>
          {follow ? 'Mettre en pause' : 'Reprendre'}
        </button>
        <span className="mute push">
          {service &&
            (status === 'ouvert'
              ? plural(shown.length, 'ligne')
              : status === 'attente'
                ? 'Connexion en cours'
                : status)}
        </span>
      </div>
      {!service ? (
        <p className="empty">Choisissez un service pour lire ses logs.</p>
      ) : (
        <div className="logs">
          <div
            ref={list}
            className="lines mono"
            role="log"
            aria-live="off"
            // biome-ignore lint/a11y/noNoninteractiveTabindex: zone défilante, accessible au clavier
            tabIndex={0}
            onScroll={(e) => {
              const el = e.currentTarget
              setFollow(el.scrollHeight - el.scrollTop - el.clientHeight < 40)
            }}
          >
            {visible.map((l) => (
              <p key={l.key} className={l.stream === 'stderr' ? 'err' : undefined}>
                <time>{known(l.at) ? time(new Date(l.at)) : ''}</time>
                {all && <Source service={tasks.get(l.taskId)?.service} />}
                {several && <i>{tasks.get(l.taskId)?.slot ?? '?'}</i>}
                <span>{l.text}</span>
              </p>
            ))}
            {shown.length === 0 && (
              <p className="mute">
                {lines.length
                  ? 'Aucune ligne ne correspond au filtre.'
                  : status === 'ouvert'
                    ? all
                      ? 'Aucun service n’a encore rien écrit.'
                      : 'Ce service n’a encore rien écrit.'
                    : ''}
              </p>
            )}
          </div>
          {!follow && (
            <button type="button" className="btn small" onClick={() => setFollow(true)}>
              Revenir au direct
            </button>
          )}
        </div>
      )}
    </Page>
  )
}

const Source = ({ service }: { service: Service | undefined }) =>
  service ? (
    <Link className="who" to="/" search={{ service: service.id }} title={service.name}>
      {service.name}
    </Link>
  ) : (
    <span className="who">arrêté</span>
  )
