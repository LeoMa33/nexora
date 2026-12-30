import { getRouteApi } from '@tanstack/react-router'
import { useState } from 'react'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import { type Grouping, groupServices, troubled } from '../lib/infra'
import { InfraMap } from '../map/Map'
import { Dot } from '../ui/parts'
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
  const { service, stack, network } = route.useSearch()
  const [wanted, setWanted] = useState<Grouping>(localStorage.getItem(MEMORY) === 'stacks' ? 'stacks' : 'networks')
  const navigate = route.useNavigate()
  if (!view) return null
  const current = view.services.find((s) => s.id === service)
  const bad = view.services.filter(troubled)
  // Un lien vers une stack ou un réseau impose la vue qui le montre.
  const by: Grouping = stack ? 'stacks' : network ? 'networks' : wanted
  const focus = stack ?? network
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
  return (
    <div className="split">
      <div className="stage">
        <div className="bar">
          <fieldset className="modes">
            <legend>Regrouper la carte par</legend>
            {MODES.map(([mode, label]) => (
              <button key={mode} type="button" aria-pressed={by === mode} onClick={() => setBy(mode)}>
                {label}
              </button>
            ))}
          </fieldset>
          <div className="groups">
            {groups.map((g) => (
              <button
                key={g.name}
                type="button"
                aria-pressed={focus === g.name}
                title={g.members.map((s) => s.name).join(', ')}
                onClick={() => setFocus(focus === g.name ? undefined : g.name)}
              >
                <Dot color={colors.get(g.name) ?? ''} /> {g.name} <span className="mute">{g.members.length}</span>
              </button>
            ))}
          </div>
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
          {outside > 0 && (
            <span className="mute push" title={view.containers.map((c) => c.name).join(', ')}>
              {plural(outside, 'conteneur')} hors de Swarm, {outside > 1 ? 'absents' : 'absent'} de la carte
            </span>
          )}
        </div>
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
          />
        )}
      </div>
      {current && (
        <ServicePanel
          key={current.id}
          service={current}
          view={view}
          onClose={() => navigate({ search: (s) => ({ ...s, service: undefined }) })}
          onOpen={(id) => navigate({ search: (s) => ({ ...s, service: id }) })}
        />
      )}
    </div>
  )
}
