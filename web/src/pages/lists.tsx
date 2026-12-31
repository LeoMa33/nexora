import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import type { Service, View } from '../api/client'
import { useLive } from '../api/live'
import { ago, bytes, dateTime, percent, plural } from '../lib/format'
import {
  everyone,
  isKube,
  isOwn,
  type Network,
  NO_STACK,
  portLabel,
  published,
  stackColors,
  stacksOf,
  TOOLS,
  troubled,
} from '../lib/infra'
import { Dot, Page, ServiceLogo, StateText, Table } from '../ui/parts'
import { AbsentDialog, RestoreDialog, StackFileDialog } from './keep'
import { askRemoval, askStack, DropNetwork, NetworkDialog } from './manage'
import { useMenus } from './menus'
import { type Arrival, MoveButtons, MoveDialog, Moves, NoCluster } from './moves'

export const ServiceLink = ({ service }: { service: Service }) =>
  service.task ? (
    <Link to="/taches">{service.name}</Link>
  ) : (
    <Link to="/" search={{ service: service.id }}>
      {service.name}
    </Link>
  )
export const StackName = ({ view, name }: { view: View; name: string }) =>
  name ? (
    <span className="cell">
      <Dot color={stackColors(view).get(name) ?? NO_STACK} /> {name}
    </span>
  ) : (
    <span className="mute">aucune</span>
  )

/** Les services qui utilisent une ressource, sous forme de liens. */
export function Users({ services }: { services: Service[] }): ReactNode {
  if (services.length === 0) return <span className="mute">aucun</span>
  return services.map((s, i) => (
    <span key={s.id}>
      {i > 0 && ', '}
      <ServiceLink service={s} />
    </span>
  ))
}

export function Services() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const menus = useMenus(view)
  const [tool, setTool] = useState<Service['orchestrator']>()
  const [gone, setGone] = useState<{ service: View['absent'][number]; forget: boolean }>()
  if (!view) return null
  const tools = [...new Set(view.services.map((s) => s.orchestrator))]
  const rows = view.services
    .filter((s) => !tool || s.orchestrator === tool)
    .sort((a, b) => Number(troubled(b)) - Number(troubled(a)))
  return (
    <Page title="Services" intro={`${plural(rows.length, 'service')}. Ceux qui ont un problème sont en tête.`}>
      {tools.length > 1 && (
        <fieldset className="seg" aria-label="Orchestrateur">
          {[undefined, ...tools].map((t) => (
            <button key={t ?? 'tous'} type="button" aria-pressed={tool === t} onClick={() => setTool(t)}>
              {t ? TOOLS[t].name : 'Tous'}
            </button>
          ))}
        </fieldset>
      )}
      <Table
        rows={rows}
        id={(s) => s.id}
        empty="Aucun service ne tourne."
        onMenu={(e, s) => menus.service(e, s)}
        columns={[
          {
            label: 'Service',
            width: '24%',
            cell: (s) => (
              <span className="cell">
                <ServiceLogo service={s} size={34} />
                <span>
                  <ServiceLink service={s} />
                  <small className="mono mute">{s.image}</small>
                </span>
              </span>
            ),
          },
          {
            label: 'État',
            width: '16%',
            cell: (s) => (
              <span>
                <StateText service={s} />
                {s.issue && (
                  <small className="mute" title={s.issue}>
                    {s.issue}
                  </small>
                )}
              </span>
            ),
          },
          { label: 'Répliques', width: '10%', cell: (s) => `${s.running} sur ${s.desired}` },
          { label: 'Stack', width: '11%', cell: (s) => <StackName view={view} name={s.stack} /> },
          {
            label: 'Ports ouverts',
            width: '12%',
            cell: (s) => published(s).map(portLabel).join(', ') || <span className="mute">aucun</span>,
          },
          {
            label: 'Processeur',
            width: '9%',
            cell: (s) => {
              const u = metrics?.services[s.id]
              return u ? percent(u.cpu) : <span className="mute">inconnu</span>
            },
          },
          {
            label: 'Mémoire',
            width: '9%',
            cell: (s) => {
              const u = metrics?.services[s.id]
              return u ? bytes(u.memory) : <span className="mute">inconnue</span>
            },
          },
          {
            label: 'Actions',
            width: '182px',
            cell: (s) =>
              isOwn(s) ? (
                <span className="mute">protégé</span>
              ) : (
                <span className="acts">
                  {(s.orchestrator === 'swarm' || (isKube(s) && !/pod|job/.test(s.mode))) && (
                    <Link to="/service" search={{ id: s.id }} className="btn small" aria-label={`Modifier ${s.name}`}>
                      Modifier
                    </Link>
                  )}
                  <button
                    type="button"
                    className="btn small alert"
                    aria-label={`Supprimer ${s.name}`}
                    onClick={() => askRemoval(s)}
                  >
                    Supprimer
                  </button>
                </span>
              ),
          },
        ]}
      />
      {view.absent.length > 0 && (
        <section>
          <h2>Services disparus</h2>
          <Table
            rows={view.absent}
            id={(a) => a.name}
            empty=""
            columns={[
              { label: 'Service', width: '26%', cell: (a) => <b>{a.name}</b> },
              { label: 'Image', cell: (a) => <span className="mono">{a.image}</span> },
              { label: 'Stack', width: '14%', cell: (a) => <StackName view={view} name={a.stack} /> },
              {
                label: 'Derniers réglages',
                width: '16%',
                cell: (a) => <span title={dateTime(a.at)}>{ago(a.at)}</span>,
              },
              {
                label: 'Actions',
                width: '182px',
                cell: (a) => (
                  <span className="acts">
                    <button
                      type="button"
                      className="btn small"
                      aria-label={`Recréer ${a.name}`}
                      onClick={() => setGone({ service: a, forget: false })}
                    >
                      Recréer
                    </button>
                    <button
                      type="button"
                      className="btn small alert"
                      aria-label={`Oublier ${a.name}`}
                      onClick={() => setGone({ service: a, forget: true })}
                    >
                      Oublier
                    </button>
                  </span>
                ),
              },
            ]}
          />
        </section>
      )}
      {gone && <AbsentDialog {...gone} onClose={() => setGone(undefined)} />}
      {view.containers.length > 0 && (
        <section>
          <h2>Conteneurs hors de tout orchestrateur</h2>
          <Table
            rows={view.containers}
            id={(c) => c.nodeId + c.name}
            empty=""
            columns={[
              { label: 'Conteneur', cell: (c) => c.name },
              { label: 'Image', cell: (c) => <span className="mono">{c.image}</span> },
              { label: 'État', cell: (c) => (c.state === 'running' ? 'en marche' : 'arrêté') },
            ]}
          />
        </section>
      )}
    </Page>
  )
}

/** Ce qu'une stack consomme, et les domaines qui mènent à elle. */
function StackUse({ view, services }: { view: View; services: Service[] }) {
  const use = useLive((s) => s.metrics)?.services
  const known = services.flatMap((s) => use?.[s.id] ?? [])
  const ids = new Set(services.map((s) => s.id))
  const hosts = [...new Set(view.sites.filter((x) => x.open && ids.has(x.service)).map((x) => x.host))]
  return (
    <p className="mute small">
      {known.length > 0 &&
        `Processeur ${percent(known.reduce((n, u) => n + u.cpu, 0))}, mémoire ${bytes(known.reduce((n, u) => n + u.memory, 0))}`}
      {known.length > 0 && <br />}
      {hosts.length > 0 ? hosts.join(', ') : 'Aucun domaine public'}
    </p>
  )
}

export function Stacks() {
  const view = useLive((s) => s.view)
  const [file, setFile] = useState<string>()
  const menus = useMenus(view)
  const [restoring, setRestoring] = useState<Service[]>()
  const [moving, setMoving] = useState<{ services: Service[]; to: Arrival }>()
  if (!view) return null
  const stacks = stacksOf(view)
  const colors = stackColors(view)
  return (
    <Page
      title="Stacks"
      intro="Une stack, un projet Compose ou un espace de noms Kubernetes regroupe les services déployés ensemble."
      aside={
        <Link to="/import" search={{}} className="btn main">
          Importer un fichier Compose
        </Link>
      }
    >
      {stacks.length === 0 && <p className="empty">Aucune stack ni projet Compose.</p>}
      {stacks.some((s) => s.kind !== 'kubernetes' && s.name !== 'nexora') && (
        <NoCluster view={view} what="une stack ou un projet Compose" />
      )}
      <div className="cards">
        <Moves view={view} />
        {stacks.map((s) => {
          const kube = s.kind === 'kubernetes'
          const bad = s.services.filter(troubled).length
          const lost = s.services.filter((x) => x.lost.length > 0)
          return (
            // biome-ignore lint/a11y/noStaticElementInteractions: les mêmes actions sont dans ses boutons
            <section key={s.kind + s.name} onContextMenu={(e) => menus.stack(e, s.kind, s.name)}>
              <header>
                <h2 style={{ color: colors.get(s.name) }}>{s.name}</h2>
              </header>
              <p className={bad ? 'state bad' : 'state good'}>
                {bad ? `${plural(bad, 'service')} à vérifier` : 'Tout fonctionne'}
              </p>
              {s.services.map((x) => (
                // biome-ignore lint/a11y/noStaticElementInteractions: les mêmes actions sont dans la fiche
                <div key={x.id} className="cell" onContextMenu={(e) => menus.service(e, x)}>
                  <ServiceLogo service={x} size={30} />
                  <Link to="/" search={{ service: x.id }}>
                    {x.shortName}
                  </Link>
                  <span className="push">
                    <StateText service={x} />
                  </span>
                </div>
              ))}
              <StackUse view={view} services={s.services} />
              <p className="mute small">
                <span className={`chip ${s.kind}`}>{TOOLS[s.kind].short}</span>{' '}
                {!kube && `${plural(s.networks.length, 'réseau', 'réseaux')}, `}
                {plural(s.volumes.length, 'volume')}
              </p>
              <span className="acts">
                <Link to="/" search={{ stack: s.name }} className="btn small">
                  Mettre en avant
                </Link>
                <Link to="/" search={{ stack: s.name, alone: true }} className="btn small">
                  Voir seule sur la carte
                </Link>
                {s.name !== 'nexora' && (
                  <button type="button" className="btn small" onClick={() => askStack(s.name, s.services)}>
                    Redémarrer
                  </button>
                )}
                {lost.length > 0 && (
                  <button type="button" className="btn small caution" onClick={() => setRestoring(lost)}>
                    Remettre les réglages Nexora
                  </button>
                )}
                {kube && (
                  <Link to="/service" search={{ stack: s.name, kube: true }} className="btn small">
                    Ajouter un service
                  </Link>
                )}
                {s.name !== 'nexora' && s.kind === 'swarm' && (
                  <>
                    <Link to="/service" search={{ stack: s.name }} className="btn small">
                      Ajouter un service
                    </Link>
                    <button type="button" className="btn small" onClick={() => setFile(s.name)}>
                      Fichier à jour
                    </button>
                    <Link to="/import" search={{ stack: s.name }} className="btn small">
                      Redéployer depuis un fichier
                    </Link>
                  </>
                )}
                {s.name !== 'nexora' && (
                  <MoveButtons
                    view={view}
                    services={s.services}
                    onAsk={(to) => setMoving({ services: s.services, to })}
                  />
                )}
              </span>
            </section>
          )
        })}
      </div>
      {file && <StackFileDialog stack={file} onClose={() => setFile(undefined)} />}
      {moving && <MoveDialog {...moving} onClose={() => setMoving(undefined)} />}
      {restoring && <RestoreDialog services={restoring} onClose={() => setRestoring(undefined)} />}
    </Page>
  )
}

export function Networks() {
  const view = useLive((s) => s.view)
  const [editing, setEditing] = useState<Network | 'new'>()
  const [dropping, setDropping] = useState<Network>()
  if (!view) return null
  return (
    <Page
      title="Réseaux"
      intro="Deux services ne peuvent se parler que s’ils partagent un réseau."
      aside={
        <button type="button" className="btn main" onClick={() => setEditing('new')}>
          Créer un réseau
        </button>
      }
    >
      <Table
        rows={view.networks}
        id={(n) => n.id}
        empty="Aucun réseau."
        columns={[
          {
            label: 'Réseau',
            width: '22%',
            cell: (n) =>
              n.ingress ? (
                <b>{n.name}</b>
              ) : (
                <Link to="/" search={{ network: n.name }}>
                  {n.name}
                </Link>
              ),
          },
          { label: 'Stack', width: '14%', cell: (n) => <StackName view={view} name={n.stack} /> },
          {
            label: 'Accès',
            width: '26%',
            cell: (n) =>
              n.ingress
                ? 'Reçoit les ports ouverts'
                : n.internal
                  ? 'Fermé, sans accès à Internet'
                  : 'Peut joindre Internet',
          },
          {
            label: 'Chiffré entre serveurs',
            width: '14%',
            cell: (n) =>
              n.driver === 'kubernetes'
                ? 'non'
                : n.scope !== 'swarm'
                  ? 'réseau d’un seul serveur'
                  : n.encrypted
                    ? 'oui'
                    : 'non',
          },
          {
            label: 'Services',
            cell: (n) =>
              n.ingress ? (
                <Users services={view.services.filter((s) => published(s).some((p) => p.mode === 'ingress'))} />
              ) : (
                <Users services={everyone(view).filter((s) => s.networks.includes(n.id))} />
              ),
          },
          {
            label: 'Actions',
            width: '110px',
            cell: (n) =>
              n.ingress || isOwn(n) || n.driver === 'kubernetes' ? (
                <span className="mute">{n.driver === 'kubernetes' ? 'géré par Kubernetes' : 'protégé'}</span>
              ) : (
                <span className="acts">
                  <button
                    type="button"
                    className="btn small"
                    aria-label={`Modifier ${n.name}`}
                    onClick={() => setEditing(n)}
                  >
                    Modifier
                  </button>
                  {!everyone(view).some((s) => s.networks.includes(n.id)) && (
                    <button
                      type="button"
                      className="btn small alert"
                      aria-label={`Supprimer ${n.name}`}
                      onClick={() => setDropping(n)}
                    >
                      Supprimer
                    </button>
                  )}
                </span>
              ),
          },
        ]}
      />
      {editing && (
        <NetworkDialog
          view={view}
          network={editing === 'new' ? undefined : editing}
          onClose={() => setEditing(undefined)}
        />
      )}
      {dropping && <DropNetwork network={dropping} onClose={() => setDropping(undefined)} />}
    </Page>
  )
}
