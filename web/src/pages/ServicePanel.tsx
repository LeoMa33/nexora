import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { api, type Point, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { ago, bytes, percent } from '../lib/format'
import {
  entryLabel,
  groupNetworks,
  idleMembers,
  isNPM,
  isOwn,
  MODES,
  portLabel,
  published,
  stackColors,
  TOOLS,
} from '../lib/infra'
import { Icon } from '../ui/Icon'
import { Dot, ServiceLogo, Spark, StateText } from '../ui/parts'
import { lostLabel, RestoreDialog } from './keep'
import { type Pair, ServiceActions } from './manage'

const TASKS: Record<string, string> = {
  running: 'en marche',
  failed: 'en échec',
  rejected: 'refusée',
  shutdown: 'arrêtée',
  complete: 'terminée',
  preparing: 'en préparation',
  starting: 'démarre',
  pending: 'en attente',
  assigned: 'attribuée',
  accepted: 'acceptée',
  ready: 'prête',
  new: 'créée',
  allocated: 'créée',
  remove: 'retirée',
  orphaned: 'perdue',
}

function Section({ title, summary, children }: { title: string; summary: string; children: ReactNode }) {
  return (
    <details>
      <summary>
        <b>{title}</b>
        <span>{summary}</span>
        <Icon name="chevron" />
      </summary>
      <div>{children}</div>
    </details>
  )
}

export function ServicePanel({
  service: s,
  view,
  onClose,
  onOpen,
  onLink,
  onEdge,
}: {
  service: Service
  view: View
  onClose: () => void
  onOpen: (id: string) => void
  onLink: (pair: Pair) => void
  onEdge: (id: string) => void
}) {
  const usage = useLive((l) => l.metrics?.services[s.id])
  const [restoring, setRestoring] = useState(false)
  const history = useQuery({
    queryKey: ['history', s.id],
    queryFn: () => unwrap(api.GET('/api/services/{id}/history', { params: { path: { id: s.id } } })),
    refetchInterval: 10_000,
  })
  const points: Point[] = history.data ?? []
  const byId = new Map(view.services.map((x) => [x.id, x]))
  const callers = view.links.filter((l) => l.to === s.id)
  const calls = view.links.filter((l) => l.from === s.id)
  const missed = view.missed.filter((l) => l.from === s.id)
  const shares = (x: Service | undefined) => x?.networks.some((n) => s.networks.includes(n))
  const networks = s.networks.map((id) => view.networks.find((n) => n.id === id)?.name ?? id)
  const unused = new Set(
    groupNetworks(view)
      .groups.filter((g) => idleMembers(view, g).some((x) => x.id === s.id))
      .map((g) => g.name),
  )
  const domains = view.links.filter((l) => l.to === s.id).flatMap((l) => l.entries)
  const nodeName = (id: string) => view.nodes.find((n) => n.id === id)?.name ?? 'serveur inconnu'
  const list = (items: View['links'], other: 'from' | 'to') =>
    items.length === 0 ? (
      <span className="mute">Aucun service</span>
    ) : (
      items.map((l) => {
        const x = byId.get(l[other])
        return (
          x && (
            <div key={x.id} className="entry">
              <button type="button" className="peer" onClick={() => onOpen(x.id)}>
                <ServiceLogo service={x} size={30} /> {x.name}
              </button>
              <button
                type="button"
                className="icon"
                title="Détail du lien"
                aria-label={`Détail du lien avec ${x.name}`}
                onClick={() => onEdge(`${l.from}>${l.to}`)}
              >
                <Icon name="infra" />
              </button>
            </div>
          )
        )
      })
    )

  return (
    <aside className="panel" aria-label={`Fiche de ${s.name}`}>
      <header>
        <ServiceLogo service={s} size={64} />
        <div>
          <h2>{s.shortName}</h2>
          <span className={`chip ${s.orchestrator}`}>{TOOLS[s.orchestrator].name}</span> <StateText service={s} />
        </div>
        <button type="button" className="icon" aria-label="Fermer la fiche" onClick={onClose}>
          <Icon name="close" />
        </button>
      </header>
      {s.issue && (
        <p className="failure">
          <b>{s.orchestrator === 'swarm' ? 'Raison donnée par Swarm' : 'Raison'}</b>
          <br />
          {s.issue}
        </p>
      )}
      {missed.map((l) => {
        const to = byId.get(l.to)
        return (
          to && (
            <div key={l.to} className="failure soft">
              <b>Appel impossible</b>
              <p>
                {l.via ? (
                  <>
                    La variable <span className="mono">{l.via}</span> désigne
                  </>
                ) : (
                  <>NPM redirige {l.entries.map(entryLabel).join(', ')} vers</>
                )}{' '}
                {to.name}, mais{' '}
                {shares(to)
                  ? 'ce nom n’existe pas sur leur réseau commun.'
                  : 'les deux services n’ont aucun réseau commun.'}
              </p>
              <button
                type="button"
                className="btn small"
                onClick={() => onLink({ from: l.from, to: l.to, host: l.host, via: l.via })}
              >
                Réparer
              </button>
            </div>
          )
        )
      })}
      {s.lost.length > 0 && (
        <div className="failure soft">
          <b>
            {s.lost.length > 1
              ? `${s.lost.length} réglages faits dans Nexora ont disparu`
              : 'Un réglage fait dans Nexora a disparu'}
          </b>
          <p>{s.lost.map(lostLabel).join(', ')}</p>
          <button type="button" className="btn small" onClick={() => setRestoring(true)}>
            Voir et remettre
          </button>
        </div>
      )}
      {restoring && <RestoreDialog services={[s]} onClose={() => setRestoring(false)} />}
      <Link to="/logs" search={{ service: s.id }} className="btn">
        Voir les logs
      </Link>
      {!isOwn(s) && !isNPM(s) && view.services.some(isNPM) && (
        <Link to="/domaines" search={{ service: s.id }} className="btn">
          Publier sur un domaine
        </Link>
      )}
      <ServiceActions service={s} />
      <div className="pair">
        <section className="gauge">
          <span>Processeur</span>
          <strong>{usage ? percent(usage.cpu) : 'inconnu'}</strong>
          <Spark values={points.map((p) => p.cpu)} floor={5} label="Processeur, 15 dernières minutes" />
        </section>
        <section className="gauge">
          <span>{s.limits.memoryBytes ? `Mémoire sur ${bytes(s.limits.memoryBytes)}` : 'Mémoire, sans limite'}</span>
          <strong>{usage ? bytes(usage.memory) : 'inconnue'}</strong>
          <Spark
            values={points.map((p) => p.memory)}
            floor={s.limits.memoryBytes || 1}
            label="Mémoire, 15 dernières minutes"
          />
        </section>
      </div>
      <dl>
        <dt>{MODES[s.mode] ?? s.mode}</dt>
        <dd>
          {s.running} sur {s.desired}
        </dd>
        <dt>{s.orchestrator === 'compose' ? 'Projet' : 'Stack'}</dt>
        <dd>
          {s.stack ? (
            <>
              <Dot color={stackColors(view).get(s.stack) ?? ''} /> {s.stack}
            </>
          ) : (
            'aucune'
          )}
        </dd>
        <dt>Image</dt>
        <dd className="mono">{s.image}</dd>
        {domains.length > 0 && (
          <>
            <dt>Exposé par NPM</dt>
            <dd>{domains.map(entryLabel).join(', ')}</dd>
          </>
        )}
        <dt>Modifié</dt>
        <dd>{ago(s.updatedAt)}</dd>
      </dl>
      <div className="pair">
        <section>
          <h3>Appelé par</h3>
          {list(callers, 'from')}
        </section>
        <section>
          <h3>Dépend de</h3>
          {list(calls, 'to')}
        </section>
      </div>
      <div className="sections">
        <Section title="Répliques" summary={`${s.tasks.length} au total`}>
          {s.tasks.map((t) => (
            <p key={t.id} className="row">
              <span>
                {TASKS[t.state] ?? t.state} sur {nodeName(t.nodeId)}
                {t.error && <small className="bad">{t.error}</small>}
              </span>
              <span className="mute">{ago(t.since)}</span>
            </p>
          ))}
          {s.tasks.length === 0 && <p className="mute">Aucune réplique.</p>}
        </Section>
        <Section title="Ports" summary={published(s).map(portLabel).join(', ') || 'aucun port ouvert'}>
          {s.ports.map((p) => (
            <p key={`${p.address}${p.published}${p.protocol}${p.target}`} className="row">
              <span className="mono">
                {p.address && `${p.address}:`}
                {p.published || 'aucun'} vers {p.target}
              </span>
              <span className="mute">
                {p.protocol}, {p.local ? 'serveur seul' : p.mode === 'host' ? 'direct' : 'tous les serveurs'}
              </span>
            </p>
          ))}
          {s.ports.length === 0 && <p className="mute">Ce service n’est joignable que par ses réseaux internes.</p>}
        </Section>
        <Section title="Variables" summary={s.env.length ? String(s.env.length) : 'aucune'}>
          {s.env.map((e) => (
            <p key={e.name} className="var mono">
              <span>{e.name}</span>
              {e.hidden ? <em>valeur masquée</em> : <span className="mute">{e.value || 'vide'}</span>}
            </p>
          ))}
          {s.env.some((e) => e.hidden) && (
            <p className="mute small">
              Une valeur qui ressemble à un secret n’est jamais envoyée à Nexora. Un secret Swarm la protégerait mieux
              qu’une variable.
            </p>
          )}
        </Section>
        <Section title="Volumes" summary={s.mounts.length ? String(s.mounts.length) : 'aucun'}>
          {s.mounts.map((m) => (
            <p key={m.target} className="var mono">
              <span>{m.target}</span>
              <span className="mute">
                {m.source || 'volume anonyme'}
                {m.readOnly && ', lecture seule'}
              </span>
            </p>
          ))}
        </Section>
        <Section
          title="Secrets et fichiers"
          summary={s.secrets.length + s.configs.length ? String(s.secrets.length + s.configs.length) : 'aucun'}
        >
          {[...s.secrets, ...s.configs].map((f) => (
            <p key={f.name + f.path} className="var mono">
              <span>{f.name}</span>
              <span className="mute">{f.path}</span>
            </p>
          ))}
        </Section>
        <Section title="Réseaux" summary={networks.length ? String(networks.length) : 'aucun'}>
          {networks.map((n) => (
            <p key={n} className="row">
              <span>{n}</span>
              {unused.has(n) && <span className="warn">aucun usage repéré</span>}
            </p>
          ))}
          {!isOwn(s) && (
            <button type="button" className="btn small" onClick={() => onLink({ from: s.id })}>
              Relier à un autre service
            </button>
          )}
        </Section>
      </div>
    </aside>
  )
}
