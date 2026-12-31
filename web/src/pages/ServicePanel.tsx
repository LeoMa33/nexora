import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { api, messageOf, type Point, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { useChooseLogo, useLogos } from '../lib/chosen'
import { adviceFor, changesOf, type Draft, type Form, sourceOf, splitImage, toDraft, toForm } from '../lib/draft'
import { ago, bytes, known, percent, plural, time } from '../lib/format'
import {
  entryLabel,
  groupNetworks,
  idleMembers,
  isKube,
  isNPM,
  isOwn,
  linkable,
  MODES,
  portLabel,
  published,
  sitesOf,
  stackColors,
  TOOLS,
} from '../lib/infra'
import { movingOf } from '../lib/moves'
import { keyOf, useIgnored } from '../lib/security'
import { sum } from '../lib/traffic'
import { Icon } from '../ui/Icon'
import { Dot, Failure, ServiceLogo, Spark, StateText } from '../ui/parts'
import { useTerminals } from '../ui/Terminals'
import { LocalPart } from './Access'
import { DefinitionDialog } from './definition'
import { Ports, Review, Running, Variables, VersionPicker, Volumes } from './Editor'
import { Health, Rights } from './fine'
import { ServiceFlaws } from './flaws'
import { GuardPart, guardSummary, LetIn } from './guard'
import { lostLabel, RestoreDialog } from './keep'
import { useLogs } from './Logs'
import { ActionDialog, type Pair, ServiceActions } from './manage'
import { MoveDialog, NoCluster } from './moves'
import { Scaler, useScaled } from './scaler'
import { FluxFacts, OutsideCalls } from './traffic'
import { ServiceEvents, ServiceTrend } from './trends'
import { TrialCard, UpdateDialog } from './trial'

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

/** Les façons dont Kubernetes ouvre un port. */
const PORTS: Record<string, string> = {
  cluster: 'dans le cluster seulement',
  node: 'tous les serveurs (NodePort)',
  balancer: 'répartiteur de charge',
}

type Part =
  | 'acces'
  | 'env'
  | 'vol'
  | 'ver'
  | 'regl'
  | 'secrets'
  | 'nets'
  | 'logs'
  | 'term'
  | 'orch'
  | 'sante'
  | 'droits'
  | 'passe'
  | 'appels'

/** L'objet Kubernetes qui décrit un service, tel que la page Objets le désigne. */
const objectOf = (s: Service) => {
  const kind = s.mode === 'stateful' ? 'statefulsets' : s.mode === 'global' ? 'daemonsets' : 'deployments'
  return `apps/${kind}/${s.name}`
}

/**
 * Les réglages d'un service, modifiables depuis sa fiche. Rien ne part
 * avant l'aperçu : les modifications s'accumulent ici, d'une rubrique à l'autre.
 */
function useEditing(s: Service, view: View) {
  const allowed = !isOwn(s) && !['pod', 'replicated-job'].includes(isKube(s) ? s.mode : '')
  const draft = useQuery({
    queryKey: ['draft', s.id, s.updatedAt],
    enabled: allowed,
    gcTime: 0,
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: () => unwrap(api.GET('/api/services/{id}/draft', { params: { path: { id: s.id } } })),
  })
  const clean = useMemo(() => draft.data && { start: draft.data, form: toForm(draft.data) }, [draft.data])
  const [touched, setTouched] = useState<{ start: Draft; form: Form }>()
  const now = touched ?? clean
  const setForm = (change: (f: Form) => Form) =>
    setTouched((t) => {
      const from = t ?? clean
      return from && { start: from.start, form: change(from.form) }
    })
  const name = (id: string) => view.networks.find((n) => n.id === id)?.name ?? id
  return {
    allowed: allowed && !draft.isError,
    failure: draft.isError ? messageOf(draft.error) : undefined,
    form: now?.form,
    start: now?.start,
    set: (part: Partial<Form>) => setForm((f) => ({ ...f, ...part })),
    setForm,
    touched: touched !== undefined,
    changes: touched ? changesOf(touched.start, toDraft(touched.form), name) : [],
    reset: () => setTouched(undefined),
  }
}

function LogoPicker({ service: s }: { service: Service }) {
  const chosen = useLogos().data?.[s.name]
  const change = useChooseLogo(s.name)
  return (
    <div className="logo-pick">
      <ServiceLogo service={s} size={56} />
      <label className="btn small">
        {change.isPending ? 'Envoi' : 'Changer le logo'}
        <input
          type="file"
          accept=".svg,.png,.webp,image/svg+xml,image/png,image/webp"
          onChange={(e) => {
            const file = e.target.files?.[0]
            if (file) change.mutate(file)
            e.target.value = ''
          }}
        />
      </label>
      {chosen && (
        <button type="button" className="btn small" onClick={() => change.mutate(undefined)}>
          Remettre l’original
        </button>
      )}
      <small className="mute">SVG, PNG ou WebP. Il sert dans Nexora, sans relancer le service.</small>
      <Failure>{change.isError && messageOf(change.error)}</Failure>
    </div>
  )
}

/** Les dernières lignes, lues seulement quand la rubrique est ouverte. */
function LastLogs({ service }: { service: Service }) {
  const { lines, status } = useLogs(service.id, 12)
  const last = [...lines].sort((a, b) => (a.at < b.at ? -1 : a.at > b.at ? 1 : a.key - b.key)).slice(-12)
  return (
    <>
      <div className="tail mono">
        {last.map((l) => (
          <p key={l.key} className={l.stream === 'stderr' ? 'err' : undefined}>
            <time>{known(l.at) ? time(new Date(l.at)) : ''}</time> {l.text}
          </p>
        ))}
        {last.length === 0 && (
          <p className="mute">{status === 'ouvert' ? 'Ce service n’a encore rien écrit.' : 'Lecture des logs.'}</p>
        )}
      </div>
      <Link to="/logs" search={{ service: service.id }} className="btn">
        Suivre tous les logs
      </Link>
    </>
  )
}

export function ServicePanel({
  service: s,
  view,
  wanted,
  onClose,
  onOpen,
  onLink,
  onEdge,
}: {
  service: Service
  view: View
  /** La partie à ouvrir d'emblée. */
  wanted?: string
  onClose: () => void
  onOpen: (id: string) => void
  onLink: (pair: Pair) => void
  onEdge: (id: string) => void
}) {
  const usage = useLive((l) => l.metrics?.services[s.id])
  const traffic = useLive((l) => l.traffic)
  const received = traffic?.on ? sum(traffic.links.filter((l) => l.to === s.id)) : undefined
  const [restoring, setRestoring] = useState(false)
  const [open, setOpen] = useState<Part>()
  const [review, setReview] = useState(false)
  const [rolling, setRolling] = useState(false)
  const [moving, setMoving] = useState(false)
  const [updating, setUpdating] = useState(false)
  const [writing, setWriting] = useState(false)
  const moved = movingOf(view, s)
  const kube = isKube(s)
  const edit = useEditing(s, view)
  const { form, start, set } = edit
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
  const nodeName = (id: string) =>
    view.nodes.find((n) => n.id === id)?.name ?? (kube ? id || 'aucun serveur' : 'serveur inconnu')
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

  const hosts = [...new Set(s.tasks.filter((t) => t.state === 'running').map((t) => nodeName(t.nodeId)))]
  const live = s.tasks.filter((t) => t.state === 'running')
  const ignored = useIgnored()
  const advice = form
    ? adviceFor({ ...form, privileged: s.privileged }, view).filter((a) => !ignored.list.includes(keyOf(s, a)))
    : []
  const file = edit.failure ? (
    <p className="mute">{edit.failure}</p>
  ) : (
    edit.allowed && <p className="mute">Lecture des réglages.</p>
  )
  const note = form?.file
  const scaled = useScaled(s)
  const scales = (form?.mode === 'replicated' || form?.mode === 'stateful') && !note && !scaled
  // La rubrique peut être sous le bas de la fiche : l'amener à l'écran.
  const reveal = (id: Part) => {
    setOpen(id)
    requestAnimationFrame(() => document.getElementById(`part-${id}`)?.scrollIntoView({ behavior: 'smooth' }))
  }
  useEffect(() => {
    if (wanted) reveal(wanted as Part)
  }, [wanted, form === undefined])
  const part = (id: Part, title: string, summary: string, children: ReactNode) => (
    <div id={`part-${id}`} className={`part${open === id ? ' open' : ''}`}>
      <button type="button" aria-expanded={open === id} onClick={() => setOpen(open === id ? undefined : id)}>
        <b>{title}</b>
        <span>{summary}</span>
        <Icon name="chevron" />
      </button>
      {open === id && <div>{children}</div>}
    </div>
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
                {l.why === 'filtre'
                  ? 'vous avez limité les appels que ce service accepte.'
                  : kube || isKube(to)
                    ? 'ce nom ou ce port n’existe pas dans le cluster.'
                    : shares(to)
                      ? 'ce nom n’existe pas sur leur réseau commun.'
                      : 'les deux services n’ont aucun réseau commun.'}
              </p>
              {l.why === 'filtre' && <LetIn view={view} from={s} to={to} port={l.port} />}
              {!kube && !isKube(to) && (
                <button
                  type="button"
                  className="btn small"
                  onClick={() => onLink({ from: l.from, to: l.to, host: l.host, via: l.via })}
                >
                  Réparer
                </button>
              )}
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
      <ServiceActions
        service={s}
        onLink={() => onLink({ from: s.id })}
        onUpdate={form && !note?.fixedImage && !s.trial ? () => setUpdating(true) : undefined}
      >
        {!isNPM(s) && !kube && !s.trial && view.services.some(isNPM) && (
          <Link to="/domaines" search={{ service: s.id }} className="btn small">
            Publier
          </Link>
        )}
      </ServiceActions>
      <TrialCard service={s} view={view} onOpen={onOpen} />
      {isOwn(s) && (
        <p className="mute">
          Ce service fait marcher Nexora. Il ne se modifie pas d’ici, pour ne pas vous couper l’accès.
        </p>
      )}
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
      <div className="stepper">
        <h3>{MODES[s.mode] ?? s.mode}</h3>
        {scales && (
          <button
            type="button"
            className="btn small"
            aria-label="Une réplique de moins"
            disabled={form.replicas === 0}
            onClick={() => set({ replicas: form.replicas - 1 })}
          >
            −
          </button>
        )}
        <b>
          {s.running} sur {scales ? form.replicas : s.desired}
        </b>
        {scales && (
          <button
            type="button"
            className="btn small"
            aria-label="Une réplique de plus"
            onClick={() => set({ replicas: form.replicas + 1 })}
          >
            +
          </button>
        )}
      </div>
      {kube && <Scaler service={s} />}
      <dl>
        {hosts.length > 0 && (
          <>
            <dt>Serveur</dt>
            <dd>{hosts.join(', ')}</dd>
          </>
        )}
        <dt>{kube ? 'Espace de noms' : s.orchestrator === 'compose' ? 'Projet' : 'Stack'}</dt>
        <dd>
          {s.stack ? (
            <>
              <Dot color={stackColors(view).get(s.stack) ?? ''} /> {s.stack}
            </>
          ) : kube ? (
            'default'
          ) : (
            'aucune'
          )}
        </dd>
        <dt>Image</dt>
        <dd className="mono">{s.image}</dd>
        {note && (
          <>
            <dt>Fichier</dt>
            <dd className="mono">{note.path}</dd>
          </>
        )}
        <dt>Modifié</dt>
        <dd>{ago(s.updatedAt)}</dd>
      </dl>
      <div className="pair">
        <section>
          <h3>Reçoit de</h3>
          {list(callers, 'from')}
        </section>
        <section>
          <h3>Dépend de</h3>
          {list(calls, 'to')}
        </section>
      </div>
      {received && traffic && (
        <>
          <section>
            <h3>Trafic reçu</h3>
            <FluxFacts flux={received} />
            {received.requests > 0 && (
              <Link to="/requetes" search={{ service: s.id }} className="btn small">
                Voir ses requêtes
              </Link>
            )}
          </section>
          <OutsideCalls service={s} live={traffic} />
        </>
      )}
      {advice.length > 0 && (
        <section className="tips">
          <h3>{advice.length > 1 ? 'Conseils' : 'Conseil'}</h3>
          {advice.map((a) => (
            <details key={a.id} className={`advice ${a.tone}`}>
              <summary>
                <b>{a.title}</b>
                <Icon name="chevron" />
              </summary>
              <p>{a.text}</p>
              {a.fix && (
                <button type="button" className="btn small" onClick={() => a.fix && edit.setForm(a.fix.apply)}>
                  {a.fix.label}
                </button>
              )}
            </details>
          ))}
        </section>
      )}
      <form
        className="sections"
        onSubmit={(e) => {
          e.preventDefault()
          setReview(true)
        }}
      >
        {part(
          'acces',
          'Accès',
          [domains.map(entryLabel).join(', '), sitesOf(view, s).join(', '), published(s).map(portLabel).join(', ')]
            .filter(Boolean)
            .join(', ') || 'interne seulement',
          <>
            {domains.length > 0 && (
              <>
                <h3>Domaines</h3>
                {view.links
                  .filter((l) => l.to === s.id && l.entries.length > 0)
                  .map((l) => (
                    <div key={l.from} className="entry">
                      <span>
                        {l.entries.map(entryLabel).join(', ')}
                        <small className="mute">vers le port {l.port || 'inconnu'}</small>
                      </span>
                      <button type="button" className="btn small" onClick={() => onEdge(`${l.from}>${l.to}`)}>
                        Modifier
                      </button>
                    </div>
                  ))}
              </>
            )}
            {form ? (
              <Ports form={form} set={set} view={view} own={s.id} />
            ) : (
              <>
                {s.ports.map((p) => (
                  <p key={`${p.address}${p.published}${p.protocol}${p.target}`} className="row">
                    <span className="mono">
                      {p.address && `${p.address}:`}
                      {p.published || 'aucun'} vers {p.target}
                    </span>
                    <span className="mute">
                      {p.protocol},{' '}
                      {PORTS[p.mode] ?? (p.local ? 'serveur seul' : p.mode === 'host' ? 'direct' : 'tous les serveurs')}
                    </span>
                  </p>
                ))}
                {s.ports.length === 0 && (
                  <p className="mute">Ce service n’est joignable que par ses réseaux internes.</p>
                )}
                {file}
              </>
            )}
            {!kube && <LocalPart view={view} service={s} />}
          </>,
        )}
        {part('appels', 'Appels permis', guardSummary(s), <GuardPart service={s} view={view} />)}
        {part(
          'env',
          'Variables',
          s.env.length ? String(s.env.length) : 'aucune',
          form ? (
            <Variables form={form} set={set} view={view} />
          ) : (
            <>
              {s.env.map((e) => (
                <p key={e.name} className="var mono">
                  <span>{e.name}</span>
                  {e.hidden ? (
                    <em>{e.from ? sourceOf(e.from) : 'valeur masquée'}</em>
                  ) : (
                    <span className="mute">{e.value || 'vide'}</span>
                  )}
                </p>
              ))}
              {file}
            </>
          ),
        )}
        {part(
          'vol',
          'Volumes',
          s.mounts.length ? String(s.mounts.length) : 'aucun',
          form ? (
            <Volumes form={form} set={set} view={view} />
          ) : (
            <>
              {s.mounts.map((m) => (
                <p key={m.target} className="var mono">
                  <span>{m.target}</span>
                  <span className="mute">
                    {m.source || 'volume anonyme'}
                    {m.readOnly && ', lecture seule'}
                  </span>
                </p>
              ))}
              {file}
            </>
          ),
        )}
        {part(
          'ver',
          'Versions',
          splitImage(s.image).tag || 'latest',
          <>
            {form && (
              <>
                {!note?.fixedImage && <VersionPicker form={form} set={set} />}
                {!note?.fixedImage && (
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={form.refresh}
                      onChange={(e) => set({ refresh: e.target.checked })}
                    />
                    Reprendre la dernière image publiée sous cette version
                  </label>
                )}
              </>
            )}
            <ServiceFlaws service={s} />
            {s.releases.length > 0 && <h3>Historique</h3>}
            {s.releases.map((r, i) => {
              const exact = r.digest ? `${r.image}@${r.digest}` : r.image
              return (
                <div key={exact} className="entry">
                  <span>
                    <b className="mono">{splitImage(r.image).tag || 'latest'}</b>
                    <small className="mute">
                      {i === 0 ? 'en service' : 'utilisée'} depuis {ago(r.at)}
                      {splitImage(r.image).repo !== splitImage(s.image).repo && `, ${splitImage(r.image).repo}`}
                    </small>
                  </span>
                  {i > 0 && form && (
                    <button
                      type="button"
                      className="btn small"
                      disabled={form.image === exact}
                      onClick={() => set({ image: exact, refresh: false })}
                    >
                      {form.image === exact ? 'Choisie' : 'Revenir à cette version'}
                    </button>
                  )}
                </div>
              )
            })}
            {form && !note && s.releases.length < 2 && (
              <p className="mute">Nexora retient les 10 dernières versions à partir de maintenant.</p>
            )}
            {form && s.previous && (
              <button type="button" className="btn small" onClick={() => setRolling(true)}>
                Remettre tous les réglages d’avant
              </button>
            )}
            {form ? <p className="mute">Revenir en arrière change l’application, pas ses données.</p> : file}
          </>,
        )}
        {part(
          'regl',
          'Réglages',
          s.limits.memoryBytes ? `${bytes(s.limits.memoryBytes)} au plus` : 'mémoire sans limite',
          form && start ? (
            <>
              <LogoPicker service={s} />
              <Running key={start.version} form={form} set={set} start={start} />
              {note ? (
                note.kept.map((k) => (
                  <p key={k} className="mute">
                    {k}
                  </p>
                ))
              ) : (
                <Link to="/service" search={{ id: s.id }} className="link">
                  Tous les réglages sur une page
                </Link>
              )}
            </>
          ) : (
            <>
              <LogoPicker service={s} />
              {file}
            </>
          ),
        )}
        {form && start && (
          <>
            {part(
              'sante',
              'Santé',
              { auto: '', kept: '', none: 'non vérifiée', command: 'vérifiée', http: 'vérifiée', tcp: 'vérifiée' }[
                form.fine.health.kind
              ] || (kube ? 'automatique' : 'selon l’image'),
              <Health key={start.version} form={form} set={set} start={start} />,
            )}
            {part(
              'droits',
              'Droits',
              form.fine.noNewPrivileges || form.fine.readOnly || form.fine.dropAll ? 'réduits' : 'habituels',
              <Rights key={start.version} form={form} set={set} />,
            )}
          </>
        )}
        {part(
          'secrets',
          'Secrets et fichiers',
          s.secrets.length + s.configs.length ? String(s.secrets.length + s.configs.length) : 'aucun',
          <>
            {[...s.secrets, ...s.configs].map((f) => (
              <p key={f.name + f.path} className="var mono">
                <span>{f.name}</span>
                <span className="mute">{f.path}</span>
              </p>
            ))}
            {form && !note && (
              <Link to="/service" search={{ id: s.id }} className="btn small">
                Ajouter ou retirer un secret
              </Link>
            )}
          </>,
        )}
        {part(
          'nets',
          'Réseaux',
          networks.length ? String(networks.length) : 'aucun',
          <>
            {networks.map((n) => (
              <p key={n} className="row">
                <span>{n}</span>
                {unused.has(n) && <span className="warn">aucun usage repéré</span>}
              </p>
            ))}
            {linkable(s) && (
              <button type="button" className="btn small" onClick={() => onLink({ from: s.id })}>
                Relier à un autre service
              </button>
            )}
          </>,
        )}
        {part('logs', 'Logs', 'dernières lignes', <LastLogs service={s} />)}
        {part(
          'passe',
          'Historique',
          'événements et mesures',
          <>
            <ServiceEvents service={s} />
            <ServiceTrend service={s} />
          </>,
        )}
        {!isOwn(s) &&
          part(
            'term',
            'Terminal',
            live.length ? 'dans le conteneur' : 'le service ne tourne pas',
            <Shells service={s} />,
          )}
        {part(
          'orch',
          TOOLS[s.orchestrator].name,
          s.constraints.length
            ? plural(s.constraints.length, 'contrainte')
            : kube
              ? 'pods et placement'
              : 'répliques et placement',
          <>
            {start && !note && (
              <dl>
                <dt>Placement</dt>
                <dd>{s.constraints.join(', ') || `au choix de ${TOOLS[s.orchestrator].short}`}</dd>
                <dt>Mise à jour</dt>
                <dd>{start.startFirst ? 'la nouvelle copie démarre d’abord' : 'l’ancienne copie s’arrête d’abord'}</dd>
                <dt>En cas d’échec</dt>
                <dd>
                  {kube
                    ? start.startFirst
                      ? 'l’ancienne version reste en service'
                      : 'le service reste arrêté'
                    : start.autoRollback
                      ? 'retour à la version précédente'
                      : 'la mise à jour s’arrête'}
                </dd>
              </dl>
            )}
            {s.tasks.map((t) => (
              <p key={t.id} className="row">
                <span>
                  {TASKS[t.state] ?? t.state} sur {nodeName(t.nodeId)}
                  {t.error && <small className="bad">{t.error}</small>}
                </span>
                <span className="mute">{ago(t.since)}</span>
              </p>
            ))}
            {s.orchestrator === 'swarm' && start && (
              <button type="button" className="btn small" onClick={() => setWriting(true)}>
                Modifier la définition
              </button>
            )}
            {kube && start && (
              <Link to="/kubernetes" search={{ vue: 'objets', objet: objectOf(s) }} className="btn small">
                Modifier la définition
              </Link>
            )}
            {moved && (
              <p>
                Un passage vers Kubernetes est en cours pour ce service.{' '}
                <Link to="/orchestrateurs">Voir où il en est</Link>
              </p>
            )}
            {!moved && view.joined && s.orchestrator === 'swarm' && !isOwn(s) && (
              <button type="button" className="btn small" onClick={() => setMoving(true)}>
                Passer à Kubernetes
              </button>
            )}
            {!isOwn(s) && s.orchestrator === 'swarm' && <NoCluster view={view} what="ce service" />}
          </>,
        )}
        {edit.touched && (
          <div className="send">
            <span className="mute">
              {edit.changes.length ? plural(edit.changes.length, 'changement') : 'Aucun changement'}
            </span>
            <button type="button" className="btn" onClick={edit.reset}>
              Annuler
            </button>
            <button type="submit" className="btn main" disabled={edit.changes.length === 0}>
              Voir les changements
            </button>
          </div>
        )}
      </form>
      {review && form && (
        <Review
          id={s.id}
          draft={toDraft(form)}
          changes={edit.changes}
          alerts={adviceFor(form, view)
            .filter((a) => a.tone === 'bad')
            .map((a) => a.title)}
          onClose={() => setReview(false)}
          onDone={() => {
            setReview(false)
            edit.reset()
          }}
        />
      )}
      {updating && form && (
        <UpdateDialog
          service={s}
          view={view}
          form={form}
          onClose={() => setUpdating(false)}
          onRoll={(image) => {
            set({ image, refresh: false })
            setUpdating(false)
            setReview(true)
          }}
        />
      )}
      {writing && <DefinitionDialog service={s} onClose={() => setWriting(false)} />}
      {moving && <MoveDialog services={[s]} onClose={() => setMoving(false)} />}
      {rolling && <ActionDialog service={s} action="rollback" onClose={() => setRolling(false)} />}
    </aside>
  )
}

/** Ouvre un terminal dans une réplique qui tourne. */
function Shells({ service: s }: { service: Service }) {
  const open = useTerminals((t) => t.open)
  const nodes = useLive((x) => x.view?.nodes)
  const live = s.tasks.filter((t) => t.state === 'running')
  if (live.length === 0) return <p className="mute">Un terminal ne s’ouvre que dans un conteneur en marche.</p>
  return (
    <>
      <p className="mute">
        Ce que vous changez hors d’un volume disparaît à la prochaine relance. Pour un réglage durable, passez par la
        fiche.
      </p>
      {live.map((t, i) => {
        const label = live.length > 1 ? `${s.name}, copie ${t.slot || i + 1}` : s.name
        return (
          <p key={t.id} className="row">
            <span>
              {live.length > 1 ? `Copie ${t.slot || i + 1}` : 'Conteneur'} sur{' '}
              {nodes?.find((n) => n.id === t.nodeId)?.name ?? t.nodeId}
            </span>
            <button type="button" className="btn small" onClick={() => open(s, t.id, label)}>
              Ouvrir un terminal
            </button>
          </p>
        )
      })}
    </>
  )
}
