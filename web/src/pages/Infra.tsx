import { getRouteApi } from '@tanstack/react-router'
import { useState } from 'react'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import { groupNetworks, isNPM, isOwn, stacksOf, troubled } from '../lib/infra'
import { VISITORS } from '../map/layout'
import { InfraMap } from '../map/Map'
import { Dialog } from '../ui/parts'
import { Strip } from '../ui/Strip'
import { RestoreDialog } from './keep'
import { LinkPanel, NetworkPanel, OutsidePanel } from './LinkPanel'
import { LinkDialog, NetworkDialog, type Pair } from './manage'
import { npmFor, PublishDialog } from './publish'
import { ServicePanel } from './ServicePanel'

const route = getRouteApi('/app/')

export function Infra() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const { service, link, stack, network: wanted } = route.useSearch()
  const [pair, setPair] = useState<Pair>()
  const [publishing, setPublishing] = useState<{ service?: string; plain?: Pair }>()
  const [editing, setEditing] = useState<{ without?: string }>()
  const [restoring, setRestoring] = useState(false)
  const navigate = route.useNavigate()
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
  const setStack = (name?: string) => navigate({ search: (s) => ({ ...s, stack: name, network: undefined }) })
  const open = (id?: string) => navigate({ search: (s) => ({ ...s, service: id, link: undefined }) })
  const openNetwork = (name?: string) =>
    navigate({ search: (s) => ({ ...s, service: undefined, link: undefined, stack: undefined, network: name }) })
  const openLink = (id?: string) => navigate({ search: (s) => ({ ...s, service: undefined, link: id }) })
  // Un trait vers l'extérieur ou vers NPM sert à publier : la fenêtre du domaine s'ouvre.
  const connect = ({ from, to }: Pair) => {
    const ends = [from, to].filter((x) => x !== undefined)
    const isDoor = (id: string) => id === VISITORS || view.services.some((s) => s.id === id && isNPM(s))
    if (!ends.some(isDoor) || (to === undefined && from !== VISITORS)) return setPair({ from, to })
    const plain = ends.length === 2 && !ends.includes(VISITORS) && !ends.every(isDoor)
    setPublishing({ service: ends.find((x) => !isDoor(x)), plain: plain ? { from, to } : undefined })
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
            view={view}
            metrics={metrics}
            selected={link ?? current?.id}
            stack={stack}
            network={network?.name}
            onSelect={open}
            onStack={setStack}
            onNetwork={openNetwork}
            onEdge={openLink}
            onOutside={() => openLink(VISITORS)}
            onLink={connect}
          />
        )}
      </div>
      {link === VISITORS && (
        <OutsidePanel view={view} onClose={() => openLink()} onLink={openLink} onPublish={() => setPublishing({})} />
      )}
      {link && link !== VISITORS && (
        <LinkPanel key={link} id={link} view={view} onClose={() => openLink()} onOpen={open} onRepair={setPair} />
      )}
      {!link && !current && network && (
        <NetworkPanel
          view={view}
          network={network}
          onClose={() => openNetwork()}
          onLink={openLink}
          onOpen={open}
          onEdit={(without) => setEditing({ without })}
        />
      )}
      {!link && current && (
        <ServicePanel
          key={current.id}
          service={current}
          view={view}
          onClose={() => open()}
          onLink={setPair}
          onEdge={openLink}
          onOpen={open}
        />
      )}
      {restoring && <RestoreDialog services={lost} onClose={() => setRestoring(false)} />}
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
