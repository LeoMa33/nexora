import { useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, useNavigate } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { api, unwrap } from './api/client'
import { openStream, useLive } from './api/live'
import { bytes, percent, time } from './lib/format'
import { troubled } from './lib/infra'
import { upgrading } from './pages/engine'
import { Asked } from './pages/manage'
import { Icon, type IconName, Logo } from './ui/Icon'
import { ContextMenu } from './ui/Menu'
import { ServiceLogo } from './ui/parts'
import { Terminals } from './ui/Terminals'
import { Works } from './ui/Works'

const NAV = [
  [
    ['/', 'infra', 'Infrastructure'],
    ['/requetes', 'requests', 'Requêtes'],
    ['/logs', 'logs', 'Logs'],
    ['/historique', 'history', 'Historique'],
  ],
  [
    ['/services', 'services', 'Services'],
    ['/stacks', 'stacks', 'Stacks'],
    ['/taches', 'tasks', 'Tâches'],
    ['/reseaux', 'networks', 'Réseaux'],
    ['/acces', 'access', 'Accès'],
    ['/domaines', 'domains', 'Domaines'],
    ['/stockage', 'storage', 'Stockage'],
    ['/secrets', 'secrets', 'Secrets et fichiers'],
  ],
  [
    ['/orchestrateurs', 'orchestrators', 'Orchestrateurs'],
    ['/kubernetes', 'kubernetes', 'Kubernetes'],
    ['/serveurs', 'servers', 'Serveurs'],
    ['/registres', 'registries', 'Registres'],
    ['/securite', 'security', 'Sécurité'],
    ['/alertes', 'alerts', 'Alertes'],
    ['/connexion', 'account', 'Connexion'],
  ],
] as const satisfies readonly (readonly (readonly [string, IconName, string])[])[]

export function Shell() {
  const queries = useQueryClient()
  const view = useLive((s) => s.view)
  useEffect(() => openStream(() => queries.invalidateQueries({ queryKey: ['session'] })), [queries])
  return (
    <div className="app">
      <header className="top">
        <Link to="/" className="brand">
          <Logo /> Nexora
        </Link>
        <Search />
        <Link to="/service" search={{}} className="btn main push">
          Créer un service
        </Link>
        <button
          type="button"
          className="btn"
          onClick={() =>
            unwrap(api.POST('/api/logout')).finally(() => queries.invalidateQueries({ queryKey: ['session'] }))
          }
        >
          Se déconnecter
        </button>
      </header>
      <Banner />
      <Asked />
      <ContextMenu />
      <Works />
      <div className="frame-body">
        <Nav />
        <main>{view ? <Outlet /> : <p className="empty">Lecture de votre infrastructure.</p>}</main>
      </div>
      <Terminals />
    </div>
  )
}

function Nav() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const bad = view?.services.filter(troubled).length ?? 0
  const count: Record<string, number | undefined> = {
    '/services': view?.services.length,
    '/taches': view?.tasks.length,
    '/stacks': new Set(view?.services.map((s) => s.stack).filter(Boolean)).size,
  }
  const linked = view?.orchestrators.some((o) => o.kind === 'kubernetes')
  const node = view?.nodes.length === 1 ? view.nodes[0] : undefined
  const use = node && metrics?.nodes[node.id]
  return (
    <nav className="side" aria-label="Navigation principale">
      {NAV.map((group) => (
        <div key={group[0][0]}>
          {group
            .filter(([to]) => to !== '/kubernetes' || linked)
            .map(([to, icon, label]) => (
              <Link
                key={to}
                to={to}
                activeOptions={{ exact: true, includeSearch: false }}
                activeProps={{ className: 'on' }}
              >
                <span className="ic">
                  <Icon name={icon} />
                </span>
                <span>{label}</span>
                {to === '/services' && bad > 0 ? (
                  <b className="al" title={`${bad} à vérifier`}>
                    {bad}
                  </b>
                ) : count[to] ? (
                  <b>{count[to]}</b>
                ) : null}
              </Link>
            ))}
        </div>
      ))}
      {node && use && (
        <div className="host">
          <b title={node.name}>{node.name}</b>
          <span>État</span>
          <span className={node.ready ? 'state good' : 'state bad'}>{node.ready ? 'joignable' : 'injoignable'}</span>
          <span>Processeur</span>
          <span>{percent(use.cpu)}</span>
          <span>Mémoire</span>
          <span>{bytes(use.memoryUsed)}</span>
        </div>
      )}
    </nav>
  )
}

/** Dit clairement qui ne répond plus. Vos services, eux, ne dépendent pas de Nexora. */
function Banner() {
  const { view, connected, lostAt } = useLive()
  const queries = useQueryClient()
  // Ne pas alerter pour une coupure de quelques secondes.
  const [late, setLate] = useState(false)
  const lost = view !== null && !connected
  useEffect(() => {
    if (!lost) return setLate(false)
    const t = setTimeout(() => setLate(true), 4000)
    return () => clearTimeout(t)
  }, [lost])
  if (late && upgrading(queries))
    return (
      <div className="banner" role="status">
        <b>Docker se met à jour sur votre serveur.</b> Vos services et Nexora sont arrêtés, ils reviennent seuls dans
        une minute ou deux.
      </div>
    )
  if (late && lostAt)
    return (
      <div className="banner" role="status">
        <b>Nexora ne répond plus. Vos services ne dépendent pas de lui et continuent de tourner.</b> Dernier état connu
        à {time(lostAt)}. La connexion reprendra seule.
      </div>
    )
  if (view?.ready && !view.online && connected)
    return (
      <div className="banner" role="status">
        <b>Nexora n’arrive plus à lire Swarm.</b> {view.problem} Dernier état connu à {time(new Date(view.seenAt))}.
      </div>
    )
  return null
}

function Search() {
  const view = useLive((s) => s.view)
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const found = useMemo(() => {
    const words = q.trim().toLowerCase().split(/\s+/).filter(Boolean)
    if (words.length === 0) return []
    return (view?.services ?? [])
      .filter((s) =>
        words.every((w) => `${s.name} ${s.image} ${s.ports.map((p) => p.published)}`.toLowerCase().includes(w)),
      )
      .slice(0, 8)
  }, [q, view])
  const open = (id: string) => {
    setQ('')
    navigate({ to: '/', search: { service: id } })
  }
  return (
    <search onKeyDown={(e) => e.key === 'Escape' && setQ('')}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (found[0]) open(found[0].id)
        }}
      >
        <input
          type="search"
          aria-label="Rechercher un service"
          placeholder="Rechercher un service, une image ou un port"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      </form>
      {q.trim() && (
        <div className="results">
          {found.map((s) => (
            <button key={s.id} type="button" onClick={() => open(s.id)}>
              <ServiceLogo service={s} size={34} />
              <span>
                {s.name}
                <small className="mono mute">{s.image}</small>
              </span>
            </button>
          ))}
          {found.length === 0 && <p className="mute">Aucun service ne correspond.</p>}
        </div>
      )}
    </search>
  )
}
