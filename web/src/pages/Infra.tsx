import { getRouteApi } from '@tanstack/react-router'
import { useState } from 'react'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import { type Grouping, groupServices, isOwn, troubled } from '../lib/infra'
import { InfraMap } from '../map/Map'
import { Strip } from '../ui/Strip'
import { RestoreDialog } from './keep'
import { LinkDialog, NetworkDialog, type Pair } from './manage'
import { ServicePanel } from './ServicePanel'

const route = getRouteApi('/app/')
const MEMORY = 'nexora.carte'
const MODES: [Grouping, string][] = [
  ['networks', 'Réseaux'],
  ['stacks', 'Stacks'],
]

export function Infra() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const { service, stack, network: networkName } = route.useSearch()
  const [wanted, setWanted] = useState<Grouping>(localStorage.getItem(MEMORY) === 'stacks' ? 'stacks' : 'networks')
  const [pair, setPair] = useState<Pair>()
  const [editing, setEditing] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const navigate = route.useNavigate()
  if (!view) return null
  const current = view.services.find((s) => s.id === service)
  const bad = view.services.filter(troubled)
  // Un lien vers une stack ou un réseau impose la vue qui le montre.
  const by: Grouping = stack ? 'stacks' : networkName ? 'networks' : wanted
  const focus = stack ?? networkName
  const network = by === 'networks' ? view.networks.find((n) => n.name === networkName) : undefined
  const { groups, colors } = groupServices(view, by)
  const setFocus = (name?: string) =>
    navigate({
      search: (s) => ({
        ...s,
        stack: by === 'stacks' ? name : undefined,
        network: by === 'networks' ? name : undefined,
      }),
    })
  const setBy = (next: Grouping) => {
    localStorage.setItem(MEMORY, next)
    setWanted(next)
    navigate({ search: (s) => ({ ...s, stack: undefined, network: undefined }) })
  }
  const outside = view.containers.length
  const lost = view.services.filter((s) => s.lost.length > 0)
  return (
    <div className="split">
      <div className="stage">
        <div className="bar">
          <fieldset className="modes">
            <legend>Colorer la carte par</legend>
            {MODES.map(([mode, label]) => (
              <button key={mode} type="button" aria-pressed={by === mode} onClick={() => setBy(mode)}>
                {label}
              </button>
            ))}
          </fieldset>
          <Strip
            key={by}
            label={by === 'networks' ? 'Chercher un réseau' : 'Chercher une stack'}
            selected={focus}
            onPick={setFocus}
            items={groups.map((g) => ({
              name: g.name,
              count: g.members.length,
              color: colors.get(g.name) ?? '',
              title: g.members.map((s) => s.name).join(', '),
            }))}
          />
          {network && (
            <button type="button" className="btn small" disabled={isOwn(network)} onClick={() => setEditing(true)}>
              Modifier le réseau
            </button>
          )}
        </div>
        {(bad.length > 0 || outside > 0 || lost.length > 0) && (
          <div className="bar second">
            {bad.map((s) => (
              <button
                key={s.id}
                type="button"
                className="btn small alert"
                onClick={() => navigate({ search: (q) => ({ ...q, service: s.id }) })}
              >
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
                {plural(outside, 'conteneur')} hors de Swarm et de Compose
              </span>
            )}
          </div>
        )}
        {view.services.length === 0 ? (
          <p className="empty">{view.ready ? 'Aucun service ne tourne dans ce Swarm.' : view.problem}</p>
        ) : (
          <InfraMap
            view={view}
            metrics={metrics}
            selected={current?.id}
            by={by}
            focus={focus}
            onSelect={(id) => navigate({ search: (s) => ({ ...s, service: id }) })}
            onFocus={setFocus}
            onLink={setPair}
          />
        )}
      </div>
      {current && (
        <ServicePanel
          key={current.id}
          service={current}
          view={view}
          onClose={() => navigate({ search: (s) => ({ ...s, service: undefined }) })}
          onLink={setPair}
          onOpen={(id) => navigate({ search: (s) => ({ ...s, service: id }) })}
        />
      )}
      {restoring && <RestoreDialog services={lost} onClose={() => setRestoring(false)} />}
      {pair && <LinkDialog view={view} pair={pair} onClose={() => setPair(undefined)} />}
      {editing && network && <NetworkDialog view={view} network={network} onClose={() => setEditing(false)} />}
    </div>
  )
}
