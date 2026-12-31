import { getRouteApi, Link } from '@tanstack/react-router'
import { type MouseEvent, useState } from 'react'
import type { View } from '../api/client'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import { groupNetworks, isNPM, isOwn, linkable, only, stacksOf, troubled } from '../lib/infra'
import { VISITORS } from '../map/layout'
import { InfraMap, type Target } from '../map/Map'
import { openMenu } from '../ui/Menu'
import { Dialog } from '../ui/parts'
import { Strip } from '../ui/Strip'
import { RestoreDialog } from './keep'
import { LinkPanel, NetworkPanel, OutsidePanel } from './LinkPanel'
import { LinkDialog, NetworkDialog, type Pair } from './manage'
import { useMenus } from './menus'
import { npmFor, PublishDialog } from './publish'
import { ServicePanel } from './ServicePanel'
import { LastRequests, RequestPanel, TrafficSwitch, useTrafficShown } from './traffic'

const route = getRouteApi('/app/')

export function Infra() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const traffic = useLive((s) => s.traffic)
  const live = useTrafficShown()
  const { service, part, link, request, stack, alone, tool, network: wanted } = route.useSearch()
  const [pair, setPair] = useState<Pair>()
  const [publishing, setPublishing] = useState<{ service?: string; plain?: Pair }>()
  const [editing, setEditing] = useState<{ without?: string }>()
  const [restoring, setRestoring] = useState(false)
  const [linking, setLinking] = useState(false)
  const navigate = route.useNavigate()
  const menus = useMenus(view)
  if (!view) return null
  const current = view.services.find((s) => s.id === service)
  const bad = view.services.filter(troubled)
  const network = view.networks.find((n) => n.name === wanted)
  const { groups, colors } = groupNetworks(view)
  // Une même stack peut exister dans deux orchestrateurs : la carte les montre ensemble.
  const pieces = stacksOf(view)
  const stacks = [...new Set(pieces.map((s) => s.name))].map((name) => ({
    name,
    services: pieces.filter((s) => s.name === name).flatMap((s) => s.services),
  }))
  const setStack = (name?: string) =>
    navigate({ search: (s) => ({ ...s, stack: name, alone: undefined, network: undefined }) })
  const open = (id?: string) =>
    navigate({ search: (s) => ({ ...s, service: id, part: undefined, link: undefined, request: undefined }) })
  const openNetwork = (name?: string) =>
    navigate({
      search: (s) => ({
        ...s,
        service: undefined,
        link: undefined,
        request: undefined,
        stack: undefined,
        alone: undefined,
        network: name,
      }),
    })
  const openLink = (id?: string) =>
    navigate({ search: (s) => ({ ...s, service: undefined, request: undefined, link: id }) })
  const openRequest = (id?: string) =>
    navigate({ search: (s) => ({ ...s, service: undefined, link: undefined, request: id }) })
  // Un trait vers l'extérieur ou vers NPM sert à publier : la fenêtre du domaine s'ouvre.
  const connect = ({ from, to }: Pair) => {
    const ends = [from, to].filter((x) => x !== undefined)
    const isDoor = (id: string) => id === VISITORS || view.services.some((s) => s.id === id && isNPM(s))
    if (!ends.some(isDoor) || (to === undefined && from !== VISITORS)) return setPair({ from, to })
    const plain = ends.length === 2 && !ends.includes(VISITORS) && !ends.every(isDoor)
    setPublishing({ service: ends.find((x) => !isDoor(x)), plain: plain ? { from, to } : undefined })
  }
  const shown = tool
    ? only(view, (s) => s.orchestrator === tool)
    : alone && stack
      ? only(view, (s) => s.stack === stack)
      : view
  const setTool = (kind?: typeof tool) => navigate({ search: kind && kind !== tool ? { tool: kind } : {} })
  const menu = (e: MouseEvent, on: Target) => {
    if (on.kind === 'service') {
      const s = view.services.find((x) => x.id === on.id)
      if (s) menus.service(e, s, () => setPair({ from: s.id }))
    } else if (on.kind === 'outside')
      openMenu(e, 'Extérieur', 'Ports ouverts et domaines', [
        [
          { label: 'Publier un service', run: () => setPublishing({}) },
          { label: 'Voir ce qui est ouvert', run: () => openLink(VISITORS) },
          { label: 'Voir les domaines', run: () => navigate({ to: '/domaines', search: {} }) },
        ],
      ])
    else if (on.kind === 'edge') {
      const ends = [on.from, on.to].flatMap((id) => view.services.find((s) => s.id === id) ?? [])
      openMenu(
        e,
        on.from === VISITORS ? `Extérieur vers ${ends[0]?.name}` : ends.map((s) => s.name).join(' vers '),
        'Lien',
        [
          [{ label: 'Voir ou modifier le lien', run: () => openLink(on.id) }],
          ends.map((s) => ({ label: `Ouvrir ${s.name}`, run: () => open(s.id) })),
        ],
      )
    } else if (on.kind === 'network')
      openMenu(e, on.name, 'Réseau', [[{ label: 'Voir le réseau', run: () => openNetwork(on.name) }]])
    else if (on.kind === 'stack') menus.stack(e, on.tool, on.name)
    else if (on.kind === 'frame') menus.frame(e, on.tool)
    else
      openMenu(e, 'Carte', view.nodes.length === 1 ? (view.nodes[0]?.name ?? '') : '', [
        menus.create(),
        [{ label: 'Tout voir', run: on.fit }],
      ])
  }
  const guest = view.services.find((s) => s.id === publishing?.service)
  const chosenNPM = view.services.find(
    (s) => isNPM(s) && [publishing?.plain?.from, publishing?.plain?.to].includes(s.id),
  )
  const npm = chosenNPM ?? npmFor(view, guest)
  const outside = view.containers.length
  const lost = view.services.filter((s) => s.lost.length > 0)
  return (
    <div className="split">
      <div className="stage">
        <div className="bar">
          <Strip
            label="Chercher réseau ou stack"
            selected={network ? `n/${network.name}` : stack && `s/${stack}`}
            onPick={(id) => (id?.startsWith('s/') ? setStack(id.slice(2)) : openNetwork(id?.slice(2)))}
            items={[
              ...groups.map((g) => ({
                id: `n/${g.name}`,
                name: g.name,
                family: 'Réseaux',
                count: g.members.length,
                color: colors.get(g.name),
                title: g.members.map((s) => s.name).join(', '),
              })),
              ...stacks.map((s) => ({
                id: `s/${s.name}`,
                name: s.name,
                family: 'Stacks',
                count: s.services.length,
                title: s.services.map((x) => x.name).join(', '),
              })),
            ]}
          />
          {(alone || tool) && (
            <button type="button" className="btn small" onClick={() => setTool()}>
              Revoir toute la carte
            </button>
          )}
          {network && (
            <button
              type="button"
              className="btn small"
              disabled={isOwn(network) || network.driver === 'kubernetes'}
              onClick={() => setEditing({})}
            >
              Modifier le réseau
            </button>
          )}
          <button type="button" className="btn small" onClick={() => setLinking(true)}>
            Relier deux services
          </button>
          <TrafficSwitch view={view} live={traffic} />
        </div>
        {(bad.length > 0 || outside > 0 || lost.length > 0) && (
          <div className="bar second">
            {bad.map((s) => (
              <button key={s.id} type="button" className="btn small alert" onClick={() => open(s.id)}>
                {s.name} : {s.state === 'down' ? 'en panne' : 'dégradé'}
              </button>
            ))}
            {lost.length > 0 && (
              <button type="button" className="btn small caution" onClick={() => setRestoring(true)}>
                {lost.length > 1 ? `${lost.length} services ont` : `${lost[0]?.name} a`} perdu des réglages Nexora
              </button>
            )}
            {outside > 0 && (
              <span className="mute push" title={view.containers.map((c) => c.name).join(', ')}>
                {plural(outside, 'conteneur')} hors de tout orchestrateur
              </span>
            )}
          </div>
        )}
        {view.services.length === 0 ? (
          <p className="empty">{view.ready ? 'Aucun service ne tourne.' : view.problem}</p>
        ) : (
          <InfraMap
            key={tool ?? (alone ? stack : '')}
            view={shown}
            metrics={metrics}
            selected={link ?? current?.id}
            stack={alone ? undefined : stack}
            network={network?.name}
            onSelect={open}
            onStack={setStack}
            onTool={setTool}
            onNetwork={openNetwork}
            onEdge={openLink}
            onOutside={() => openLink(VISITORS)}
            onLink={connect}
            onMenu={menu}
            live={live}
            onRequest={openRequest}
          />
        )}
        <KubeInvite view={view} />
        {live && <LastRequests view={view} live={live} onPick={openRequest} />}
      </div>
      {request && (
        <RequestPanel key={request} view={view} id={request} onClose={() => openRequest()} onOpen={open}>
          {() => (
            <Link to="/requetes" search={{ id: request }} className="btn">
              Voir toutes les requêtes
            </Link>
          )}
        </RequestPanel>
      )}
      {link === VISITORS && (
        <OutsidePanel view={view} onClose={() => openLink()} onLink={openLink} onPublish={() => setPublishing({})} />
      )}
      {link && link !== VISITORS && (
        <LinkPanel key={link} id={link} view={view} onClose={() => openLink()} onOpen={open} onRepair={setPair} />
      )}
      {!link && !request && !current && network && (
        <NetworkPanel
          view={view}
          network={network}
          onClose={() => openNetwork()}
          onLink={openLink}
          onOpen={open}
          onEdit={(without) => setEditing({ without })}
        />
      )}
      {!link && !request && current && (
        <ServicePanel
          key={current.id}
          wanted={part}
          service={current}
          view={view}
          onClose={() => open()}
          onLink={setPair}
          onEdge={openLink}
          onOpen={open}
        />
      )}
      {restoring && <RestoreDialog services={lost} onClose={() => setRestoring(false)} />}
      {linking && (
        <LinkStart
          view={view}
          onClose={() => setLinking(false)}
          onPick={(p) => {
            setLinking(false)
            connect(p)
          }}
        />
      )}
      {pair && <LinkDialog view={view} pair={pair} onClose={() => setPair(undefined)} />}
      {editing && network && (
        <NetworkDialog view={view} network={network} {...editing} onClose={() => setEditing(undefined)} />
      )}
      {publishing && npm && (
        <PublishDialog
          view={view}
          npm={npm}
          service={guest}
          onClose={() => setPublishing(undefined)}
          onPlain={
            publishing.plain &&
            (() => {
              setPair(publishing.plain)
              setPublishing(undefined)
            })
          }
        />
      )}
      {publishing && !npm && (
        <Dialog
          title={guest ? `Publier ${guest.name}` : 'Publier un service'}
          onClose={() => setPublishing(undefined)}
          onSubmit={() => setPublishing(undefined)}
          actions={null}
          cancel="Fermer"
        >
          <p>
            Aucun Nginx Proxy Manager ne tourne sur vos serveurs. Sans lui, un service ne se publie qu’en ouvrant un
            port, depuis « Modifier » dans sa fiche.
          </p>
        </Dialog>
      )}
    </div>
  )
}

/** Relier sans tracer de trait : les deux points se choisissent dans des listes. */
function LinkStart({ view, onPick, onClose }: { view: View; onPick: (p: Pair) => void; onClose: () => void }) {
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const list = view.services.filter((s) => linkable(s) || isNPM(s))
  return (
    <Dialog
      title="Relier deux services"
      onClose={onClose}
      onSubmit={() => onPick({ from, to })}
      actions={
        <button type="submit" className="btn main" disabled={!from || !to}>
          Continuer
        </button>
      }
    >
      <p className="mute">Vous pouvez aussi tirer un trait sur la carte, depuis le point bleu d’un service.</p>
      <div className="field">
        <label htmlFor="lien-de">Premier service</label>
        <select id="lien-de" value={from} onChange={(e) => setFrom(e.target.value)}>
          <option value="">Choisir</option>
          {list
            .filter((s) => s.id !== to)
            .map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
        </select>
      </div>
      <div className="field">
        <label htmlFor="lien-a">À relier à</label>
        <select id="lien-a" value={to} onChange={(e) => setTo(e.target.value)}>
          <option value="">Choisir</option>
          <option value={VISITORS}>Internet, par un domaine</option>
          {list
            .filter((s) => s.id !== from)
            .map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
        </select>
      </div>
    </Dialog>
  )
}

const HUSH = 'nexora.sans-kubernetes'

/** La place de Kubernetes sur la carte tant qu'il n'est pas installé. */
function KubeInvite({ view }: { view: View }) {
  const [hidden, setHidden] = useState(() => localStorage.getItem(HUSH) === '1')
  if (hidden || !view.ready || view.orchestrators.some((o) => o.kind === 'kubernetes')) return null
  return (
    <div className="invite">
      <b>Kubernetes</b>
      <span>Pas encore installé sur ce serveur.</span>
      <Link to="/orchestrateurs" className="btn small">
        Créer le cluster
      </Link>
      <button
        type="button"
        className="btn small"
        onClick={() => {
          localStorage.setItem(HUSH, '1')
          setHidden(true)
        }}
      >
        Masquer
      </button>
    </div>
  )
}
