import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { api, type Request, type Service, type Traffic, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { bytes, time } from '../lib/format'
import {
  barOf,
  delayText,
  edgeOf,
  errorText,
  type Flux,
  groupBy,
  outcome,
  PROTOCOLS,
  rateText,
  scaleFor,
  sum,
  toneOf,
} from '../lib/traffic'
import { Icon } from '../ui/Icon'
import { Dialog, Failure, ServiceLogo } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

const KEY = 'nexora.trafic'

/** Montrer ou non le trafic sur la carte. La mesure, elle, continue. */
export function useShown(): [boolean, (on: boolean) => void] {
  const [on, setOn] = useState(() => localStorage.getItem(KEY) !== 'non')
  return [
    on,
    (next) => {
      localStorage.setItem(KEY, next ? 'oui' : 'non')
      setOn(next)
    },
  ]
}

export function useSensor(node: string | undefined) {
  return useQuery({
    queryKey: ['sensor', node],
    enabled: node !== undefined,
    queryFn: () => unwrap(api.GET('/api/nodes/{node}/sensor', { params: { path: { node: node ?? '' } } })),
  })
}

/** Active ou arrête la mesure, sur chaque serveur dont l'agent répond. */
export function SensorDialog({ view, on, onClose }: { view: View; on: boolean; onClose: () => void }) {
  const queries = useQueryClient()
  const { submit, pending, identity } = useSensitive({
    action: async () => {
      for (const node of view.agents)
        await unwrap(api.POST('/api/nodes/{node}/sensor/{way}', { params: { path: { node, way: on ? 'on' : 'off' } } }))
    },
    onDone: () => {
      queries.invalidateQueries({ queryKey: ['sensor'] })
      onClose()
    },
  })
  return (
    <Dialog
      title={on ? 'Mesurer le trafic' : 'Arrêter la mesure du trafic'}
      onClose={onClose}
      onSubmit={submit}
      actions={
        <button type="submit" className="btn main" disabled={pending}>
          {pending ? 'En cours' : on ? 'Activer la mesure' : 'Arrêter la mesure'}
        </button>
      }
    >
      {on ? (
        <>
          <p>
            Nexora lira une copie du début des échanges entre vos conteneurs, pour compter les requêtes et suivre leur
            parcours. Aucun service n’est modifié ni relancé.
          </p>
          <p>
            <b>Ce qui est gardé :</b> l’adresse sans ses paramètres, le code de réponse et la durée, en mémoire
            seulement. Les valeurs des requêtes SQL sont remplacées par « ? ». Les mots de passe, cookies et contenus ne
            sont jamais gardés.
          </p>
          <p className="mute">
            La mesure tourne à part, avec les droits de lire le réseau du serveur. Elle prend au plus un cœur de
            processeur et 256 Mio de mémoire, et vos services passent avant elle.
          </p>
        </>
      ) : (
        <p>Les requêtes et les débits gardés en mémoire seront oubliés. Vos services ne sont pas touchés.</p>
      )}
      {identity}
    </Dialog>
  )
}

/** L'interrupteur au-dessus de la carte. */
export function TrafficSwitch({ view, live }: { view: View; live: Traffic | null }) {
  const [shown, setShown] = useShown()
  const [asking, setAsking] = useState(false)
  const on = !!live?.on && shown
  return (
    <>
      <button
        type="button"
        className="switch push"
        role="switch"
        aria-checked={on}
        onClick={() => {
          if (!live?.on) {
            setShown(true)
            return setAsking(true)
          }
          setShown(!shown)
          dispatchEvent(new Event(KEY))
        }}
      >
        <i /> Trafic en direct
      </button>
      {asking && <SensorDialog view={view} on onClose={() => setAsking(false)} />}
    </>
  )
}

/** La même réponse que l'interrupteur, ailleurs sur la page. */
export function useTrafficShown(): Traffic | null {
  const live = useLive((s) => s.traffic)
  const [, again] = useState(0)
  useEffect(() => {
    const look = () => again((n) => n + 1)
    addEventListener(KEY, look)
    return () => removeEventListener(KEY, look)
  }, [])
  return live?.on && localStorage.getItem(KEY) !== 'non' ? live : null
}

export function useRequests(filter: { text?: string; service?: string; failed?: boolean; limit?: number }, on = true) {
  return useQuery({
    queryKey: ['requests', filter],
    enabled: on,
    queryFn: () => unwrap(api.GET('/api/traffic/requests', { params: { query: filter } })),
    refetchInterval: 2000,
    placeholderData: (old) => old,
  })
}

/** Les dernières requêtes, sous la carte. */
export function LastRequests({ view, live, onPick }: { view: View; live: Traffic; onPick: (id: string) => void }) {
  const list = useRequests({ limit: 4 })
  const visits = live.links.filter((l) => l.from === '')
  // Un visiteur ne compte qu'une fois, à son entrée.
  const flux = sum(visits.filter((l) => l.protocol === 'http' || l.requests > 0))
  const scale = scaleFor([...groupBy(live.links, edgeOf).values()].map((l) => sum(l).perMinute))
  return (
    <section className="last" aria-label="Dernières requêtes">
      <div>
        <h2>Dernières requêtes</h2>
        <b>{rateText(flux.perMinute)}</b>
        <span className="mute">
          {scale > 1 ? `1 trait = ${new Intl.NumberFormat('fr-FR').format(scale)} requêtes` : '1 trait = 1 requête'}
        </span>
      </div>
      <div className="mono">
        {(list.data ?? []).map((r) => {
          const last = view.services.find((s) => s.id === r.route.at(-1))
          return (
            <button key={r.id} type="button" onClick={() => onPick(r.id)}>
              <span className="mute">{time(new Date(r.at))}</span>
              <span>{r.host}</span>
              <span>
                {r.method} {r.path}
              </span>
              <span>{last?.shortName}</span>
              <span>{delayText(r.took)}</span>
              <b className={toneOf(r)}>{outcome(r)}</b>
            </button>
          )
        })}
        {list.data?.length === 0 && <p className="mute">Aucune requête depuis le démarrage de la mesure.</p>}
      </div>
    </section>
  )
}

/** Débit, durées et erreurs, pour un lien ou un service. */
export function FluxFacts({ flux }: { flux: Flux }) {
  return (
    <dl>
      <dt>Débit</dt>
      <dd>
        {flux.requests > 0 || flux.bytes === 0 ? `${rateText(flux.perMinute)}, ` : ''}
        {bytes(flux.bytes)}/s
      </dd>
      {flux.median > 0 && (
        <>
          <dt>Durée médiane</dt>
          <dd>
            {delayText(flux.median)}
            <small className="mute"> et 95 % sous {delayText(flux.slow)}</small>
          </dd>
        </>
      )}
      {flux.requests > 0 && (
        <>
          <dt>Erreurs, 5 dernières min</dt>
          <dd className={flux.errors > 0 ? 'bad' : undefined}>{errorText(flux)}</dd>
        </>
      )}
      {flux.protocols.length > 0 && (
        <>
          <dt>Protocole</dt>
          <dd>{flux.protocols.map((p) => PROTOCOLS[p]).join(', ')}</dd>
        </>
      )}
    </dl>
  )
}

/** Les adresses extérieures qu'un service appelle, en retrait comme sur la carte. */
export function OutsideCalls({ service: s, live }: { service: Service; live: Traffic }) {
  const out = groupBy(
    live.links.filter((l) => l.from === s.id && l.to === ''),
    (l) => `${l.host}:${l.port}`,
  )
  if (out.size === 0) return null
  return (
    <section>
      <h3>Appelle à l’extérieur</h3>
      {[...out].slice(0, 12).map(([where, l]) => (
        <p key={where} className="mute">
          <span className="mono">{where.replace(/:443$/, '')}</span>, {bytes(sum(l).bytes)}/s
        </p>
      ))}
    </section>
  )
}

const nameOf = (view: View, id: string) => view.services.find((s) => s.id === id)?.name ?? 'Extérieur'

/** Le parcours d'une requête, étape par étape. */
export function RequestPanel({
  view,
  id,
  onClose,
  onOpen,
  children,
}: {
  view: View
  id: string
  onClose: () => void
  onOpen: (service: string) => void
  children?: (steps: Request[]) => React.ReactNode
}) {
  const trail = useQuery({
    queryKey: ['request', id],
    queryFn: () => unwrap(api.GET('/api/traffic/requests/{id}', { params: { path: { id } } })),
    // Les étapes et la requête d'origine n'arrivent pas toutes en même temps.
    refetchInterval: (q) => (q.state.dataUpdateCount < 4 ? 2000 : false),
    retry: 3,
    retryDelay: 1500,
  })
  const root = trail.data?.request
  const steps = trail.data?.steps ?? []
  const guess = steps.some((s) => s.guess)
  const last = steps.at(-1)
  const web = steps.filter((s) => s.protocol === 'http')
  const failed = [...steps].reverse().find((s) => s.failed)
  const target = (failed ?? web.at(-1) ?? last)?.to
  return (
    <aside className="panel" aria-label="Parcours d’une requête">
      <header>
        <div>
          <h2>{root ? `${root.method} ${root.path}` : 'Requête'}</h2>
        </div>
        <button type="button" className="icon" aria-label="Fermer le détail" onClick={onClose}>
          <Icon name="close" />
        </button>
      </header>
      <Failure>{trail.isError && trail.error.message}</Failure>
      {root && (
        <>
          <dl>
            {root.host && (
              <>
                <dt>Domaine</dt>
                <dd>{root.host}</dd>
              </>
            )}
            <dt>Réponse</dt>
            <dd className={toneOf(root)}>
              <b>{outcome(root)}</b>
            </dd>
            <dt>Durée totale</dt>
            <dd>{delayText(root.took)}</dd>
            <dt>Reçue à</dt>
            <dd>{time(new Date(root.at))}</dd>
          </dl>
          {failed && failed !== root && (
            <p className="failure">
              {nameOf(view, failed.to)} a répondu par une erreur{failed.code > 0 && ` ${failed.code}`} à{' '}
              {nameOf(view, failed.from)}.
            </p>
          )}
          <section className="trail">
            <h3>Parcours</h3>
            {root.from && (
              <Step
                service={view.services.find((s) => s.id === root.from)}
                title={nameOf(view, root.from)}
                detail={root.public ? 'reçoit le visiteur et transmet' : 'envoie la requête'}
                onOpen={() => onOpen(root.from)}
              />
            )}
            {steps.map((s) => (
              <Step
                key={s.id}
                service={view.services.find((x) => x.id === s.to)}
                title={nameOf(view, s.to)}
                detail={
                  s === root ? '' : s.protocol === 'http' ? `${s.method} ${s.path}` : s.path || PROTOCOLS[s.protocol]
                }
                took={delayText(s.took)}
                bad={s.failed}
                bar={barOf(s, root)}
                onOpen={() => onOpen(s.to)}
              />
            ))}
          </section>
          {guess && (
            <p className="mute">
              Plusieurs requêtes se croisaient à ce moment. Une étape a été rattachée à la plus probable.
            </p>
          )}
          <div className="acts">
            {children?.(steps)}
            {target && (
              <Link to="/logs" search={{ service: target }} className="btn">
                Logs de {view.services.find((s) => s.id === target)?.shortName}
              </Link>
            )}
          </div>
        </>
      )}
    </aside>
  )
}

function Step({
  service,
  title,
  detail,
  took,
  bad,
  bar,
  onOpen,
}: {
  service: Service | undefined
  title: string
  detail: string
  took?: string
  bad?: boolean
  bar?: { left: string; width: string }
  onOpen: () => void
}) {
  return (
    <button type="button" className={bad ? 'step bad' : 'step'} onClick={onOpen}>
      {service && <ServiceLogo service={service} size={34} />}
      <span>
        <span>
          <b>{title}</b>
          {took && <small>{took}</small>}
        </span>
        {detail && (
          <small className="mute" title={detail}>
            {detail}
          </small>
        )}
        {bar && (
          <span className="lapse">
            <i style={bar} />
          </span>
        )}
      </span>
    </button>
  )
}
