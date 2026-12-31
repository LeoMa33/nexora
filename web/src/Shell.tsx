import { useQueryClient } from '@tanstack/react-query'
import { Link, Outlet, useNavigate } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { api, unwrap } from './api/client'
import { openStream, useLive } from './api/live'
import { bytes, percent, time } from './lib/format'
import { stacksOf, TOOLS, troubled } from './lib/infra'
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
        <Link to="/import" search={{}} className="btn push">
          Importer
        </Link>
        <Link to="/service" search={{}} className="btn main">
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
  const [slim, setSlim] = useState(() => localStorage.getItem(SLIM) === '1')
  const fold = () => {
    localStorage.setItem(SLIM, slim ? '0' : '1')
    setSlim(!slim)
  }
  return (
    <nav className={slim ? 'side slim' : 'side'} aria-label="Navigation principale">
      {NAV.map((group) => (
        <div key={group[0][0]}>
          {group
            .filter(([to]) => to !== '/kubernetes' || linked)
            .map(([to, icon, label]) => (
              <Link
                key={to}
                to={to}
                title={slim ? label : undefined}
                aria-label={slim ? label : undefined}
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
          <Gauge part={use.cpu / 100} />
          <span>Mémoire</span>
          <span>{bytes(use.memoryUsed)}</span>
          <Gauge part={use.memoryUsed / use.memoryTotal} />
        </div>
      )}
      <button
        type="button"
        className="fold"
        aria-expanded={!slim}
        title={slim ? 'Déplier le menu' : undefined}
        onClick={fold}
      >
        <span className="ic">
          <svg
            width="18"
            height="18"
            viewBox="0 0 18 18"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.600"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
          >
            <path d={slim ? 'M3 3v12M7 9h8M12 6l3 3-3 3' : 'M3 3v12M15 9H7M10 6L7 9l3 3'} />
          </svg>
        </span>
        <span>{slim ? 'Déplier le menu' : 'Réduire le menu'}</span>
      </button>
    </nav>
  )
}

const SLIM = 'nexora.menu'

const Gauge = ({ part }: { part: number }) => (
  <i className={part > 0.9 ? 'level bad' : 'level'} aria-hidden="true">
    <i style={{ width: `${Math.min(100, Math.max(1, part * 100))}%` }} />
  </i>
)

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
      .slice(0, 6)
  }, [q, view])
  // Domaines, stacks et serveurs : chacun mène là où il se règle.
  const places = useMemo(() => {
    const text = q.trim().toLowerCase()
    if (!text || !view) return []
    const fits = (x: string) => x.toLowerCase().includes(text)
    const name = (id: string) => view.services.find((s) => s.id === id)?.name
    const hosts = [...new Map(view.sites.map((x) => [x.host, x])).values()].filter((x) => fits(x.host))
    return [
      ...hosts.slice(0, 4).map((x) => ({
        id: `d/${x.host}`,
        title: x.host,
        text: `Domaine vers ${name(x.service) ?? 'un autre service'}`,
        go: () => navigate({ to: '/domaines', search: {} }),
      })),
      ...stacksOf(view)
        .filter((s) => fits(s.name))
        .slice(0, 3)
        .map((s) => ({
          id: `s/${s.kind}/${s.name}`,
          title: s.name,
          text: `Stack, ${TOOLS[s.kind].name}`,
          go: () => navigate({ to: '/', search: { stack: s.name } }),
        })),
      ...view.nodes
        .filter((n) => fits(n.name))
        .slice(0, 3)
        .map((n) => ({ id: `n/${n.id}`, title: n.name, text: 'Serveur', go: () => navigate({ to: '/serveurs' }) })),
    ]
  }, [q, view, navigate])
  const open = (id: string) => {
    setQ('')
    navigate({ to: '/', search: { service: id } })
  }
  return (
    <search onKeyDown={(e) => e.key === 'Escape' && setQ('')}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (found[0]) return open(found[0].id)
          setQ('')
          places[0]?.go()
        }}
      >
        <input
          type="search"
          aria-label="Rechercher"
          placeholder="Rechercher un service, une image, un domaine"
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
          {places.map((x) => (
            <button
              key={x.id}
              type="button"
              onClick={() => {
                setQ('')
                x.go()
              }}
            >
              <span>
                {x.title}
                <small className="mute">{x.text}</small>
              </span>
            </button>
          ))}
          {found.length + places.length === 0 && <p className="mute">Rien ne correspond.</p>}
        </div>
      )}
    </search>
  )
}
