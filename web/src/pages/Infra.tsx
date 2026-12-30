import { getRouteApi } from '@tanstack/react-router'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import { stacksOf, troubled } from '../lib/infra'
import { InfraMap } from '../map/Map'
import { ServicePanel } from './ServicePanel'

const route = getRouteApi('/app/')

export function Infra() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const { service, stack } = route.useSearch()
  const navigate = route.useNavigate()
  if (!view) return null
  const current = view.services.find((s) => s.id === service)
  const bad = view.services.filter(troubled)
  const outside = view.containers.length
  return (
    <div className="split">
      <div className="stage">
        <div className="bar">
          <select
            aria-label="Stack mise en avant"
            value={stack ?? ''}
            onChange={(e) => navigate({ search: (s) => ({ ...s, stack: e.target.value || undefined }) })}
          >
            <option value="">Toute l’infrastructure</option>
            {stacksOf(view).map((s) => (
              <option key={s.name}>{s.name}</option>
            ))}
          </select>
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
            focus={stack}
            onSelect={(id) => navigate({ search: (s) => ({ ...s, service: id }) })}
            onFocus={(name) => navigate({ search: (s) => ({ ...s, stack: name }) })}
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
