import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import type { Service, View } from '../api/client'
import { useLive } from '../api/live'
import { ago, bytes, dateTime, percent, plural } from '../lib/format'
import { isOwn, type Network, portLabel, published, stackColors, stacksOf, troubled } from '../lib/infra'
import { Dot, Page, ServiceLogo, StateText, Table } from '../ui/parts'
import { AbsentDialog, RestoreDialog, StackFileDialog } from './keep'
import { ActionDialog, DropNetwork, NetworkDialog } from './manage'

const ServiceLink = ({ service }: { service: Service }) => (
  <Link to="/" search={{ service: service.id }}>
    {service.name}
  </Link>
)
export const StackName = ({ view, name }: { view: View; name: string }) =>
  name ? (
    <span className="cell">
      <Dot color={stackColors(view).get(name) ?? ''} /> {name}
    </span>
  ) : (
    <span className="mute">aucune</span>
  )

/** Docker nomme par 64 caractères un volume créé sans nom. */
const anonymous = (name: string) => /^[0-9a-f]{64}$/.test(name)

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
  const [dropping, setDropping] = useState<Service>()
  const [gone, setGone] = useState<{ service: View['absent'][number]; forget: boolean }>()
  if (!view) return null
  const rows = [...view.services].sort((a, b) => Number(troubled(b)) - Number(troubled(a)))
  return (
    <Page title="Services" intro={`${plural(rows.length, 'service')}. Ceux qui ont un problème sont en tête.`}>
      <Table
        rows={rows}
        id={(s) => s.id}
        empty="Aucun service ne tourne."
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
                  {s.orchestrator === 'swarm' && (
                    <Link to="/service" search={{ id: s.id }} className="btn small" aria-label={`Modifier ${s.name}`}>
                      Modifier
                    </Link>
                  )}
                  <button
                    type="button"
                    className="btn small alert"
                    aria-label={`Supprimer ${s.name}`}
                    onClick={() => setDropping(s)}
                  >
                    Supprimer
                  </button>
                </span>
              ),
          },
        ]}
      />
      {dropping && <ActionDialog service={dropping} action="remove" onClose={() => setDropping(undefined)} />}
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
          <h2>Conteneurs hors de Swarm et de Compose</h2>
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

export function Stacks() {
  const view = useLive((s) => s.view)
  const [file, setFile] = useState<string>()
  const [restoring, setRestoring] = useState<Service[]>()
  if (!view) return null
  const stacks = stacksOf(view)
  const colors = stackColors(view)
  return (
    <Page
      title="Stacks"
      intro="Une stack, ou un projet Compose, regroupe les services déployés ensemble."
      aside={
        <Link to="/import" search={{}} className="btn main">
          Importer un fichier Compose
        </Link>
      }
    >
      {stacks.length === 0 && <p className="empty">Aucune stack ni projet Compose.</p>}
      <div className="cards">
        {stacks.map((s) => {
          const bad = s.services.filter(troubled).length
          const lost = s.services.filter((x) => x.lost.length > 0)
          return (
            <section key={s.name}>
              <header>
                <h2 style={{ color: colors.get(s.name) }}>{s.name}</h2>
                <Link to="/" search={{ stack: s.name }}>
                  Voir sur la carte
                </Link>
              </header>
              <p className={bad ? 'state bad' : 'state good'}>
                {bad ? `${plural(bad, 'service')} à vérifier` : 'Tout fonctionne'}
              </p>
              {s.services.map((x) => (
                <div key={x.id} className="cell">
                  <ServiceLogo service={x} size={30} />
                  <Link to="/" search={{ service: x.id }}>
                    {x.shortName}
                  </Link>
                  <span className="push">
                    <StateText service={x} />
                  </span>
                </div>
              ))}
              <p className="mute small">
                {plural(s.networks.length, 'réseau', 'réseaux')}, {plural(s.volumes.length, 'volume')}
              </p>
              <span className="acts">
                {lost.length > 0 && (
                  <button type="button" className="btn small caution" onClick={() => setRestoring(lost)}>
                    Remettre les réglages Nexora
                  </button>
                )}
                {s.name !== 'nexora' && s.services[0]?.orchestrator === 'swarm' && (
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
              </span>
            </section>
          )
        })}
      </div>
      {file && <StackFileDialog stack={file} onClose={() => setFile(undefined)} />}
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
        empty="Aucun réseau dans ce Swarm."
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
            cell: (n) => (n.scope !== 'swarm' ? 'réseau d’un seul serveur' : n.encrypted ? 'oui' : 'non'),
          },
          {
            label: 'Services',
            cell: (n) =>
              n.ingress ? (
                <Users services={view.services.filter((s) => published(s).some((p) => p.mode === 'ingress'))} />
              ) : (
                <Users services={view.services.filter((s) => s.networks.includes(n.id))} />
              ),
          },
          {
            label: 'Actions',
            width: '110px',
            cell: (n) =>
              n.ingress || isOwn(n) ? (
                <span className="mute">protégé</span>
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
                  {!view.services.some((s) => s.networks.includes(n.id)) && (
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

export function Storage() {
  const view = useLive((s) => s.view)
  if (!view) return null
  const binds = view.services.flatMap((s) =>
    s.mounts.filter((m) => m.type === 'bind').map((m) => ({ ...m, service: s })),
  )
  return (
    <Page title="Stockage" intro="Les volumes gardent les données quand un service est remplacé.">
      <Table
        rows={[...view.volumes].sort((a, b) => Number(anonymous(a.name)) - Number(anonymous(b.name)))}
        id={(v) => v.nodeId + v.name}
        empty="Aucun volume sur ces serveurs."
        columns={[
          {
            label: 'Volume',
            width: '34%',
            cell: (v) =>
              anonymous(v.name) ? (
                <span className="mono mute" title={v.name}>
                  anonyme {v.name.slice(0, 12)}
                </span>
              ) : (
                <b className="mono">{v.name}</b>
              ),
          },
          { label: 'Stack', cell: (v) => <StackName view={view} name={v.stack} /> },
          { label: 'Serveur', cell: (v) => view.nodes.find((n) => n.id === v.nodeId)?.name ?? '' },
          { label: 'Type', cell: (v) => (v.driver === 'local' ? 'disque du serveur' : v.driver) },
          {
            label: 'Utilisé par',
            width: '26%',
            cell: (v) => (
              <Users
                services={view.services.filter((s) => s.mounts.some((m) => m.type === 'volume' && m.source === v.name))}
              />
            ),
          },
        ]}
      />
      {binds.length > 0 && (
        <section>
          <h2>Dossiers du serveur</h2>
          <Table
            rows={binds}
            id={(b) => b.service.id + b.target}
            empty=""
            columns={[
              { label: 'Dossier', cell: (b) => <span className="mono">{b.source}</span> },
              { label: 'Dans le service', cell: (b) => <span className="mono">{b.target}</span> },
              { label: 'Droits', cell: (b) => (b.readOnly ? 'lecture' : 'lecture et écriture') },
              { label: 'Service', cell: (b) => <ServiceLink service={b.service} /> },
            ]}
          />
        </section>
      )}
    </Page>
  )
}

export function Servers() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  if (!view) return null
  const meter = (label: string, used: number, total: number, text: string) => (
    <div className="meter">
      <span>{label}</span>
      <span>{text}</span>
      <i>
        <b
          className={total && used / total > 0.9 ? 'full' : undefined}
          style={{ width: `${total ? Math.min(100, (used / total) * 100) : 0}%` }}
        />
      </i>
    </div>
  )
  return (
    <Page title="Serveurs" intro={`${plural(view.nodes.length, 'serveur')} dans ce cluster Swarm.`}>
      <div className="cards">
        {view.nodes.map((n) => {
          const u = metrics?.nodes[n.id]
          return (
            <section key={n.id}>
              <header>
                <h2>{n.name}</h2>
                <span className={n.ready ? 'state good' : 'state bad'}>{n.ready ? 'joignable' : 'injoignable'}</span>
              </header>
              <p className="mute">
                {n.role === 'manager' ? 'Dirige le cluster' : 'Exécute des services'}, Docker {n.engine},{' '}
                {plural(n.cpus, 'cœur')}
              </p>
              {n.availability !== 'active' && (
                <p className="state warn">
                  {n.availability === 'drain'
                    ? 'Vidé : aucun service n’y est placé'
                    : 'En pause : aucun nouveau service n’y est placé'}
                </p>
              )}
              {u ? (
                <>
                  {meter('Processeur', u.cpu, 100, percent(u.cpu))}
                  {meter('Mémoire', u.memoryUsed, u.memoryTotal, `${bytes(u.memoryUsed)} sur ${bytes(u.memoryTotal)}`)}
                  {meter('Disque', u.diskUsed, u.diskTotal, `${bytes(u.diskUsed)} sur ${bytes(u.diskTotal)}`)}
                </>
              ) : (
                <p className="mute">L’agent de ce serveur ne répond pas.</p>
              )}
            </section>
          )
        })}
      </div>
    </Page>
  )
}
