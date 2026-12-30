import { type ReactNode, useId, useState } from 'react'
import { create } from 'zustand'
import { ApiError, api, type LinkWork, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import {
  bridged,
  entryLabel,
  everyone,
  impactOf,
  isDatabase,
  isKube,
  isOwn,
  isProxy,
  joinable,
  linkable,
  type Network,
  namesOn,
  sharedNetworks,
} from '../lib/infra'
import { Dialog, Field, ServiceLogo } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { BridgeDialog } from './bridge'

type Change = {
  network?: string
  create?: string
  add: Service[]
  remove: Service[]
  hosts?: Record<string, string>
  overlap: string[]
  /** Le lien concerné, à suivre sur la carte. */
  link: { kind: LinkWork['kind']; from?: string; to?: string }
}

const workId = () => `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`

/**
 * Lance un changement et rend la main dès que la carte le montre : elle dit la
 * suite, échec compris. Un refus immédiat reste dans la fenêtre.
 */
export function launch(view: View, c: Change): Promise<void> {
  const id = workId()
  let stop = () => {}
  const shown = new Promise<void>((done) => {
    stop = useLive.subscribe((s) => s.view?.works.some((w) => w.id === id) && done())
  })
  return Promise.race([send(view, c, id), shown]).finally(() => stop())
}

export async function send(view: View, c: Change, id?: string) {
  const target = view.networks.find((n) => n.id === c.network)
  const nameOf = (id: string) => view.services.find((s) => s.id === id)?.name ?? id
  const res = await unwrap(
    api.POST('/api/networks', {
      body: {
        network: c.network,
        create: c.create,
        add: c.add.map((s) => ({ service: s.id, names: namesOn(view, target, c.add, s, c.hosts?.[s.id]) })),
        remove: c.remove.map((s) => s.id),
        overlap: c.overlap,
        track: id
          ? {
              id,
              kind: c.link.kind,
              from: c.link.from ?? '',
              to: c.link.to ?? '',
              name: c.create ?? target?.name ?? '',
            }
          : undefined,
      },
    }),
  )
  if (res.failed.length > 0) {
    const lines = res.failed.map((f) => `${nameOf(f.service)} : ${f.reason}`)
    throw new ApiError(502, `Le changement n’est fait qu’en partie. ${lines.join(' ')}`)
  }
  if (res.pending.length > 0)
    throw new ApiError(
      504,
      `Swarm relance encore ${res.pending.map(nameOf).join(', ')} après plus d’une minute. Le changement n’est pas confirmé : suivez l’état du service dans sa fiche.`,
    )
}

type Overlap = [string[], (ids: string[]) => void]

/** Dit, service par service, si la relance se verra. */
export function RelaunchNote({
  services,
  joining,
  overlap: [accepted, accept] = [[], undefined],
}: {
  services: Service[]
  /** La relance vient de l'ajout d'un réseau. */
  joining?: boolean
  overlap?: Overlap | [string[], undefined]
}) {
  const by = (x: ReturnType<typeof impactOf>) => services.filter((s) => impactOf(s, accepted) === x)
  const [smooth, brief, cut] = [by('smooth'), by('brief'), by('cut')]
  const optional = services.filter((s) => impactOf(s) === 'cut' && s.relaunch.optional)
  const list = (x: Service[]) => x.map((s) => s.name).join(', ')
  return (
    <>
      {smooth.length > 0 && (
        <p>
          <b>{list(smooth)}</b> : relance sans coupure. L’ancienne copie s’arrête quand la nouvelle répond.
        </p>
      )}
      {brief.length > 0 && (
        <p>
          <b>{list(brief)}</b> : la nouvelle copie démarre avant l’arrêt de l’ancienne. Sans contrôle de santé, rien ne
          dit quand elle est prête : quelques requêtes peuvent échouer.
        </p>
      )}
      {cut.map((s) => (
        <p key={s.id} className="cutting">
          <b>{s.name} sera coupé quelques secondes.</b> {s.relaunch.reason}
          {isProxy(s) && joining && ' Pour l’éviter, faites entrer l’autre service dans un réseau où il est déjà.'}
        </p>
      ))}
      {accept &&
        optional.map((s) => (
          <label key={s.id} className="check">
            <input
              type="checkbox"
              checked={accepted.includes(s.id)}
              onChange={(e) => accept(e.target.checked ? [...accepted, s.id] : accepted.filter((x) => x !== s.id))}
            />
            <span>
              Relancer {s.name} sans coupure
              <small className="mute">Deux copies écriront un instant dans son volume</small>
            </span>
          </label>
        ))}
    </>
  )
}

/** Ce que le changement provoque, dit avant de l'appliquer. */
export function Effects({ add, remove, overlap }: { add: Service[]; remove: Service[]; overlap: Overlap }) {
  const all = [...add, ...remove]
  if (all.length === 0) return null
  const swarm = all.filter((s) => s.orchestrator === 'swarm')
  const compose = all.filter((s) => s.orchestrator === 'compose')
  const stacked = swarm.some((s) => s.stack)
  const list = (x: Service[]) => x.map((s) => s.name).join(', ')
  return (
    <div className="note calm">
      <RelaunchNote services={swarm} joining={add.length > 0} overlap={overlap} />
      {compose.length > 0 && (
        <p>
          <b>{list(compose)}</b> {compose.length > 1 ? 'changent' : 'change'} de réseau sans être relancé
          {compose.length > 1 && 's'}.
        </p>
      )}
      {(stacked || compose.length > 0) && (
        <p>
          Votre fichier {stacked ? 'de stack' : ''}
          {stacked && compose.length > 0 ? ' ou ' : ''}
          {compose.length > 0 ? 'Compose' : ''} n’est pas modifié. Un redéploiement depuis ce fichier annulerait le
          changement, et Nexora vous proposerait de le remettre.
        </p>
      )}
    </div>
  )
}

/** Un nom de réseau encore libre. */
export function freeName(view: View, wish: string): string {
  const known = new Set(view.networks.map((n) => n.name))
  const base = wish.slice(0, 58)
  let name = base
  for (let i = 2; known.has(name); i++) name = `${base}_${i}`
  return name
}

/** Coupe un lien : un des deux services quitte leurs réseaux communs. */
export function CutDialog({
  view,
  from,
  to,
  via,
  entries,
  onClose,
}: {
  view: View
  from: Service
  to: Service
  via: string
  entries: string[]
  onClose: () => void
}) {
  // Figer les réseaux : ils se vident pendant le changement.
  const [networks] = useState(() => sharedNetworks(view, from, to))
  /** Les autres appels qui ne passaient que par ces réseaux. */
  const lost = (gone: Service) =>
    view.links.filter((l) => {
      if ((l.from !== gone.id && l.to !== gone.id) || (l.from === from.id && l.to === to.id)) return false
      const other = view.services.find((s) => s.id === (l.from === gone.id ? l.to : l.from))
      const common = other ? sharedNetworks(view, gone, other) : []
      return common.length > 0 && common.every((n) => networks.includes(n))
    })
  const cost = (s: Service) => (isProxy(s) ? 1000 : 0) + lost(s).length * 10 + (impactOf(s) === 'cut' ? 1 : 0)
  const [leaving, setLeaving] = useState(() => (cost(from) < cost(to) ? from.id : to.id))
  const gone = leaving === from.id ? from : to
  const overlap = useState<string[]>([])
  const run = useSensitive({
    action: async () => {
      const link = { kind: 'cut' as const, from: from.id, to: to.id }
      const [first, ...rest] = networks.map((n) => ({
        network: n.id,
        add: [],
        remove: [gone],
        overlap: overlap[0],
        link,
      }))
      // Plusieurs réseaux communs : les couper un par un, la fenêtre attend jusqu'au dernier.
      for (const c of rest) await send(view, c, workId())
      if (first) await launch(view, first)
    },
    onDone: onClose,
  })
  const nameOf = (id: string) => view.services.find((s) => s.id === id)?.name
  const others = lost(gone)
  return (
    <Dialog
      title="Couper ce lien"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Couper le lien'}
        </button>
      }
    >
      <div className="couple">
        <ServiceLogo service={from} size={44} /> <b>{from.name}</b>
        <span className="mute">vers</span>
        <ServiceLogo service={to} size={44} /> <b>{to.name}</b>
      </div>
      <fieldset className="checks ways">
        <legend>
          Qui quitte {networks.length > 1 ? 'les réseaux' : 'le réseau'} {networks.map((n) => n.name).join(', ')} ?
        </legend>
        {[from, to].map((s) => {
          const n = lost(s).length
          return (
            <label key={s.id} className="check">
              <input type="radio" name="sortant" checked={gone === s} onChange={() => setLeaving(s.id)} />
              <span>
                {s.name}
                <small className="mute">
                  {n > 0
                    ? `Coupe aussi ${plural(n, 'autre appel', 'autres appels')}`
                    : 'Aucun autre appel n’est touché'}
                </small>
              </span>
            </label>
          )
        })}
      </fieldset>
      {others.length > 0 && (
        <div className="failure">
          <b>{others.length > 1 ? 'Ces appels ne passeront plus' : 'Cet appel ne passera plus'}</b>
          {others.map((l) => (
            <p key={l.from + l.to}>
              {nameOf(l.from)} vers {nameOf(l.to)}
            </p>
          ))}
        </div>
      )}
      {entries.some((e) => !e.startsWith(':')) ? (
        <p>
          {entries.map(entryLabel).join(', ')} affichera une erreur aux visiteurs. Supprimez aussi le domaine s’il ne
          sert plus.
        </p>
      ) : (
        via && (
          <p>
            La variable <span className="mono">{via}</span> de {from.name} désignera toujours {to.name}. Tant qu’elle
            est là, la carte montrera un appel impossible.
          </p>
        )
      )}
      <Effects add={[]} remove={[gone]} overlap={overlap} />
      {run.identity}
    </Dialog>
  )
}

export type Pair = { from: string; to?: string; host?: string; via?: string }

/** Relie deux services, par un nouveau réseau ou par celui de l'un d'eux. */
export function LinkDialog({ view, pair, onClose }: { view: View; pair: Pair; onClose: () => void }) {
  const picker = useId()
  const from = view.services.find((s) => s.id === pair.from)
  const [target, setTarget] = useState(pair.to ?? '')
  const to = view.services.find((s) => s.id === target)
  const [way, setWay] = useState<string>()
  const overlap = useState<string[]>([])
  const [typed, setTyped] = useState<string>()
  const name = typed ?? (from && to ? freeName(view, `${from.shortName}_${to.shortName}`) : '')

  const shared = from && to ? view.networks.filter((n) => has(from, n) && has(to, n)) : []
  const options = from && to ? view.networks.filter((n) => !isOwn(n) && has(from, n) !== has(to, n)) : []
  // Un reverse proxy fait passer tout le reste : c'est à l'autre de le rejoindre,
  // sur son réseau le moins peuplé, pour ne pas avoir à le relancer.
  const crowd = (n: Network) => view.services.filter((s) => has(s, n)).length
  const calm = [from, to].some((s) => s && isProxy(s))
    ? options
        .filter((n) => {
          const guest = from && has(from, n) ? to : from
          return guest && !isProxy(guest) && joinable(n, guest) === ''
        })
        .sort((a, b) => crowd(a) - crowd(b))[0]
    : undefined
  const chosen = way === undefined ? calm : options.find((n) => n.id === way)
  // Déjà reliés : ne rien proposer d'office, un réseau de plus relancerait pour rien.
  const settled = shared.length > 0 && pair.via === undefined && way === undefined
  const add = from && to ? (chosen ? [from, to].filter((s) => !has(s, chosen)) : [from, to]) : []
  const run = useSensitive({
    action: () =>
      launch(view, {
        link: { kind: pair.via !== undefined ? 'repair' : 'link', from: from?.id, to: to?.id },
        network: chosen?.id,
        create: chosen ? undefined : name,
        add,
        remove: [],
        hosts: pair.host && to ? { [to.id]: pair.host } : {},
        overlap: overlap[0],
      }),
    onDone: onClose,
  })
  if (!from) return null
  if (to && bridged(from, to)) return <BridgeDialog view={view} from={from} to={to} onClose={onClose} />
  const others = view.services.filter((s) => s.id !== from.id && linkable(s))
  // Docker ne sait relier un tel service à aucun autre : le dire avant de confirmer.
  const closed = [from, to].find((s) => s?.closed)
  return (
    <Dialog
      title={pair.via !== undefined ? 'Réparer cet appel' : 'Relier deux services'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={!to || settled || closed !== undefined || run.pending}>
          {run.pending
            ? 'Vérification du lien'
            : closed
              ? 'Lien impossible'
              : settled
                ? 'Déjà reliés'
                : chosen
                  ? `Rejoindre ${chosen.name}`
                  : 'Créer le réseau et relier'}
        </button>
      }
    >
      <div className="couple">
        <ServiceLogo service={from} size={44} /> <b>{from.name}</b>
        <span className="mute">et</span>
        {pair.to && to ? (
          <>
            <ServiceLogo service={to} size={44} /> <b>{to.name}</b>
          </>
        ) : (
          <select
            id={picker}
            aria-label="Second service"
            value={target}
            onChange={(e) => {
              setTarget(e.target.value)
              setWay(undefined)
            }}
          >
            <option value="">Choisir un service</option>
            {others.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
          </select>
        )}
      </div>
      {closed && (
        <div className="note" role="alert">
          <p>
            <b>Ces deux services ne peuvent pas être reliés.</b> {closed.name} ne peut rejoindre aucun réseau.{' '}
            {closed.closed} Modifiez ce réglage dans son fichier, puis redéployez-le.
          </p>
        </div>
      )}
      {to && !closed && (
        <>
          {shared.length > 0 && pair.via === undefined && (
            <p className="mute">
              Ils se joignent déjà par {shared.map((n) => n.name).join(', ')}. Un réseau de plus n’est pas nécessaire.
            </p>
          )}
          <fieldset className="checks ways">
            <legend>Comment les relier</legend>
            <label className="check">
              <input type="radio" name="voie" checked={!settled && !chosen} onChange={() => setWay('')} />
              <span>
                Nouveau réseau, pour eux seuls
                <small className="mute">
                  {calm
                    ? 'Le plus isolé, mais relance les deux services'
                    : 'Conseillé : aucun autre service n’y a accès'}
                </small>
              </span>
            </label>
            {options.map((n) => {
              const guest = has(from, n) ? to : from
              const why = joinable(n, guest)
              const size = crowd(n)
              return (
                <label key={n.id} className="check">
                  <input
                    type="radio"
                    name="voie"
                    disabled={why !== ''}
                    checked={!settled && chosen === n}
                    onChange={() => setWay(n.id)}
                  />
                  <span>
                    {guest.name} rejoint {n.name}
                    <small className="mute">
                      {why ||
                        `${n === calm ? `Conseillé : ${(guest === to ? from : to).name} n’est pas relancé. ` : ''}Il pourra joindre ${plural(size, 'service')}`}
                    </small>
                  </span>
                </label>
              )
            })}
          </fieldset>
          {!chosen && !settled && (
            <Field
              label="Nom du réseau"
              required
              maxLength={63}
              pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]*"
              title="Lettres sans accent, chiffres, tirets et points"
              value={name}
              onChange={(e) => setTyped(e.target.value)}
            />
          )}
          {!settled && <Effects add={add} remove={[]} overlap={overlap} />}
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

const has = (s: Service, n: Network) => s.networks.includes(n.id)

/** Crée un réseau, ou change la liste des services d'un réseau existant. */
export function NetworkDialog({
  view,
  network,
  without,
  onClose,
}: {
  view: View
  network?: Network
  /** Un service à décocher d'avance. */
  without?: string
  onClose: () => void
}) {
  const before = network ? view.services.filter((s) => has(s, network)).map((s) => s.id) : []
  const [chosen, setChosen] = useState(() => before.filter((id) => id !== without))
  const [name, setName] = useState('')
  const [search, setSearch] = useState('')
  const overlap = useState<string[]>([])
  // Les membres d'abord : ce sont eux qu'on vient retirer.
  const services = view.services
    .filter((s) => !isOwn(s))
    .sort((a, b) => Number(before.includes(b.id)) - Number(before.includes(a.id)))
  const add = services.filter((s) => chosen.includes(s.id) && !before.includes(s.id))
  const remove = services.filter((s) => !chosen.includes(s.id) && before.includes(s.id))
  const run = useSensitive({
    action: () =>
      launch(view, {
        link: { kind: 'network' },
        network: network?.id,
        create: network ? undefined : name,
        add,
        remove,
        overlap: overlap[0],
      }),
    onDone: onClose,
  })
  // Les appels qui ne passaient que par ce réseau.
  const cut = network
    ? view.links.filter((l) => {
        const [a, b] = [l.from, l.to].map((id) => view.services.find((s) => s.id === id))
        return (
          a &&
          b &&
          (remove.includes(a) || remove.includes(b)) &&
          has(a, network) &&
          has(b, network) &&
          !a.networks.some((n) => n !== network.id && b.networks.includes(n))
        )
      })
    : []
  const nameOf = (id: string) => view.services.find((s) => s.id === id)?.name
  const shown = services.filter((s) => s.name.toLowerCase().includes(search.toLowerCase()))
  return (
    <Dialog
      title={network ? `Modifier ${network.name}` : 'Créer un réseau'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || add.length + remove.length === 0}>
          {run.pending ? 'En cours' : network ? 'Appliquer' : 'Créer'}
        </button>
      }
    >
      {!network && (
        <Field
          label="Nom du réseau"
          required
          maxLength={63}
          pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]*"
          title="Lettres sans accent, chiffres, tirets et points"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      )}
      <input
        type="search"
        aria-label="Chercher un service"
        placeholder="Chercher un service"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      <fieldset className="checks">
        <legend>Services reliés</legend>
        {shown.map((s) => {
          const why = network && !before.includes(s.id) ? joinable(network, s) : ''
          return (
            <label key={s.id} className="check" title={why || undefined}>
              <input
                type="checkbox"
                disabled={why !== ''}
                checked={chosen.includes(s.id)}
                onChange={(e) => setChosen((c) => (e.target.checked ? [...c, s.id] : c.filter((x) => x !== s.id)))}
              />
              <ServiceLogo service={s} size={30} /> {s.name}
              {why && <small className="mute push">réseau incompatible</small>}
            </label>
          )
        })}
        {shown.length === 0 && <p className="mute">Aucun service trouvé.</p>}
      </fieldset>
      {cut.length > 0 && (
        <div className="failure">
          <b>{cut.length > 1 ? 'Ces appels ne passeront plus' : 'Cet appel ne passera plus'}</b>
          {cut.map((l) => (
            <p key={l.from + l.to}>
              {nameOf(l.from)} vers {nameOf(l.to)}
            </p>
          ))}
        </div>
      )}
      <Effects add={add} remove={remove} overlap={overlap} />
      {run.identity}
    </Dialog>
  )
}

export function DropNetwork({ network, onClose }: { network: Network; onClose: () => void }) {
  const run = useSensitive({
    action: () => unwrap(api.DELETE('/api/networks/{id}', { params: { path: { id: network.id } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Supprimer ${network.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          Supprimer le réseau
        </button>
      }
    >
      <p>Aucun service affiché ici ne l’utilise. Docker refusera si un autre conteneur y est encore relié.</p>
      {run.identity}
    </Dialog>
  )
}

export type Action = 'restart' | 'scale' | 'stop' | 'start' | 'rollback' | 'remove'

/** Le service disparaît avant la fin de sa suppression : sa fenêtre vit hors de sa fiche, pour dire comment elle s'est finie. */
const useAsked = create<{ service?: Service; action: Action; stack?: { name: string; services: Service[] } }>(() => ({
  action: 'remove',
}))
export const askAction = (service: Service, action: Action) => useAsked.setState({ service, action })
export const askRemoval = (service: Service) => askAction(service, 'remove')
export const askStack = (name: string, services: Service[]) => useAsked.setState({ stack: { name, services } })

export function Asked() {
  const { service, action, stack } = useAsked()
  return (
    <>
      {service && (
        <ActionDialog
          key={service.id + action}
          service={service}
          action={action}
          onClose={() => useAsked.setState({ service: undefined })}
        />
      )}
      {stack && <StackDialog key={stack.name} {...stack} onClose={() => useAsked.setState({ stack: undefined })} />}
    </>
  )
}

/** Redémarre les services d'une stack l'un après l'autre. */
function StackDialog({ name, services, onClose }: { name: string; services: Service[]; onClose: () => void }) {
  const overlap = useState<string[]>([])
  const [done, setDone] = useState<string[]>([])
  const list = services.filter((s) => s.desired > 0 && s.state !== 'stopped' && !/pod|job/.test(s.mode))
  const run = useSensitive({
    action: async () => {
      // Après un échec, la reprise saute ceux qui ont déjà redémarré.
      const seen = new Set(done)
      for (const s of list) {
        if (seen.has(s.id)) continue
        await unwrap(
          api.POST('/api/services/{id}/run', {
            params: { path: { id: s.id } },
            body: { action: 'restart', replicas: 0, overlap: overlap[0].includes(s.id), purge: false, volumes: [] },
          }),
        )
        seen.add(s.id)
        setDone([...seen])
      }
    },
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Redémarrer ${name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || list.length === 0}>
          {run.pending ? `${done.length} sur ${list.length}` : 'Redémarrer'}
        </button>
      }
    >
      {list.length === 0 ? (
        <p>Aucun de ses services ne tourne.</p>
      ) : (
        <>
          <p>
            {list.length > 1
              ? `${list.length} services, l’un après l’autre. Gardez cette fenêtre ouverte jusqu’au bout.`
              : 'Un seul service.'}{' '}
            Les données sont gardées.
          </p>
          <RelaunchNote services={list} overlap={overlap} />
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

export function ServiceActions({
  service: s,
  onUpdate,
  onLink,
  children,
}: {
  service: Service
  /** Ouvre le choix de la version, pour un service que Nexora peut modifier. */
  onUpdate?: () => void
  onLink: () => void
  children?: ReactNode
}) {
  const [action, setAction] = useState<Action>()
  if (isOwn(s)) return null
  const kube = isKube(s)
  const sized = s.mode === 'replicated' || s.mode === 'stateful'
  const compose = s.orchestrator === 'compose'
  // Un pod seul ou une tâche de Kubernetes ne se relance pas.
  const fixed = kube && !sized && s.mode !== 'global'
  const off = s.desired === 0 || s.state === 'stopped'
  const button = (a: Action, label: string) => (
    <button
      type="button"
      className={`btn small${a === 'remove' ? ' alert' : ''}`}
      onClick={() => (a === 'remove' ? askRemoval(s) : setAction(a))}
    >
      {label}
    </button>
  )
  return (
    <div className="acts">
      {!fixed && ((sized || compose) && off ? button('start', 'Démarrer') : button('restart', 'Redémarrer'))}
      {(sized || compose) && !off && button('stop', 'Arrêter')}
      {kube && sized && button('scale', 'Répliques')}
      {onUpdate && (
        <button type="button" className="btn small" onClick={onUpdate}>
          Mettre à jour
        </button>
      )}
      <button type="button" className="btn small" onClick={onLink}>
        Relier à…
      </button>
      {children}
      {button('remove', 'Supprimer')}
      {action && <ActionDialog key={action} service={s} action={action} onClose={() => setAction(undefined)} />}
    </div>
  )
}

export function ActionDialog({
  service: s,
  action,
  onClose,
}: {
  service: Service
  action: Action
  onClose: () => void
}) {
  const [replicas, setReplicas] = useState(String(s.desired || 1))
  const [typed, setTyped] = useState('')
  const [purge, setPurge] = useState(false)
  const [wipe, setWipe] = useState(false)
  const view = useLive((l) => l.view)
  const overlap = useState<string[]>([])
  const swarm = s.orchestrator === 'swarm'
  const kube = isKube(s)
  const data = s.mounts.filter((m) => m.type === 'volume' && m.source)
  const volumes = [...new Set(data.map((m) => m.source))]
  const sharers = (v: string) =>
    view
      ? everyone(view).filter((x) => x.id !== s.id && x.mounts.some((m) => m.type === 'volume' && m.source === v))
      : []
  const own = volumes.filter((v) => sharers(v).length === 0)
  const common = volumes.filter((v) => sharers(v).length > 0)
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/services/{id}/run', {
          params: { path: { id: s.id } },
          body: {
            action,
            replicas: action === 'scale' ? Number(replicas) : 0,
            overlap: overlap[0].includes(s.id),
            purge,
            volumes: wipe ? own : [],
          },
        }),
      ),
    onDone: onClose,
  })
  const text: Record<Action, { title: string; label: string; body: ReactNode }> = {
    restart: {
      title: `Redémarrer ${s.name}`,
      label: 'Redémarrer',
      body: kube ? (
        <>
          <p>
            {s.relaunch.mode === 'cut'
              ? `Le service sera coupé un court instant. ${s.relaunch.reason}`
              : 'Kubernetes lance de nouveaux pods avant d’arrêter les anciens.'}
          </p>
          <p className="mute">Ses données sont gardées.</p>
        </>
      ) : swarm ? (
        <>
          <RelaunchNote services={[s]} overlap={overlap} />
          <p className="mute">Ses données sont gardées.</p>
        </>
      ) : (
        <p>
          Docker Compose arrête le service avant de le redémarrer : il sera coupé quelques secondes. Ses données sont
          gardées.
        </p>
      ),
    },
    stop: {
      title: `Arrêter ${s.name}`,
      label: 'Arrêter',
      body: <p>Le service ne répondra plus jusqu’à ce que vous le redémarriez. Ses données sont gardées.</p>,
    },
    start: { title: `Démarrer ${s.name}`, label: 'Démarrer', body: <p>Le service reprend avec ses réglages.</p> },
    scale: {
      title: `Répliques de ${s.name}`,
      label: 'Appliquer',
      body: (
        <>
          <Field
            label="Nombre de répliques"
            type="number"
            min={0}
            max={500}
            required
            value={replicas}
            onChange={(e) => setReplicas(e.target.value)}
            hint="Zéro arrête le service"
          />
          {Number(replicas) > 1 && (isDatabase(s) || data.length > 0) && (
            <p className="note">
              {isDatabase(s)
                ? 'Une base de données lancée en plusieurs répliques sur le même volume peut perdre des données.'
                : `Toutes les répliques écriront dans ${data.map((m) => m.source).join(', ')}. Vérifiez que l’application le permet.`}
            </p>
          )}
        </>
      ),
    },
    rollback: {
      title: `Revenir en arrière pour ${s.name}`,
      label: 'Revenir en arrière',
      body: (
        <>
          <p>
            {kube ? 'Kubernetes' : 'Swarm'} remet les réglages d’avant la dernière modification : image, variables,
            réseaux et répliques. Les données des volumes ne changent pas.
          </p>
          <p>
            Image remise : <span className="mono">{s.previous}</span>
            {s.previous === s.image && ', la même qu’aujourd’hui'}
          </p>
          <RelaunchNote services={[s]} overlap={overlap} />
        </>
      ),
    },
    remove: {
      title: `Supprimer ${s.name}`,
      label: 'Supprimer définitivement',
      body: (
        <>
          <p>
            Le service s’arrête et disparaît.
            {kube &&
              ' Les adresses qui ne menaient qu’à lui sont retirées aussi. Ses volumes, ses secrets et sa configuration restent dans Kubernetes.'}
            {!kube &&
              s.stack &&
              ` Votre propre fichier ${swarm ? 'de stack' : 'Compose'} n’est pas modifié : un redéploiement le recréerait.`}
          </p>
          {(!kube || own.length > 0) && (
            <fieldset className="checks ways">
              <legend>Supprimer aussi</legend>
              {!kube && (
                <label className="check">
                  <input type="checkbox" checked={purge} onChange={(e) => setPurge(e.target.checked)} />
                  <span>
                    Sa configuration
                    <small className="mute">
                      {swarm
                        ? purge
                          ? 'Les réglages gardés sur le serveur sont effacés, anciennes versions comprises. Nexora ne pourra plus recréer ce service.'
                          : 'Sinon Nexora la garde sur le serveur, pour recréer ce service depuis la liste des services.'
                        : 'Les changements de réseau que Nexora a retenus pour ce service.'}
                    </small>
                  </span>
                </label>
              )}
              {own.length > 0 && (
                <label className="check">
                  <input type="checkbox" checked={wipe} onChange={(e) => setWipe(e.target.checked)} />
                  <span>
                    {own.length > 1 ? 'Ses volumes' : 'Son volume'} et {own.length > 1 ? 'leurs' : 'ses'} données
                    <small className="mute">{own.join(', ')}</small>
                  </span>
                </label>
              )}
            </fieldset>
          )}
          {wipe && (
            <p className="note">
              Ces données seront perdues, sauf si une sauvegarde existe. Les copies déjà faites restent dans la page
              Stockage.
            </p>
          )}
          {common.map((v) => (
            <p key={v} className="mute">
              Le volume {v} est gardé : il sert aussi à{' '}
              {sharers(v)
                .map((x) => x.name)
                .join(', ')}
              .
            </p>
          ))}
          <Field
            label={`Écrivez ${s.name} pour confirmer`}
            autoComplete="off"
            spellCheck={false}
            required
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
          />
        </>
      ),
    },
  }
  const t = text[action]
  return (
    <Dialog
      title={t.title}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button
          type="submit"
          className={action === 'remove' ? 'btn danger' : 'btn main'}
          disabled={run.pending || (action === 'remove' && typed !== s.name)}
        >
          {run.pending ? 'En cours' : t.label}
        </button>
      }
    >
      {t.body}
      {run.identity}
    </Dialog>
  )
}
