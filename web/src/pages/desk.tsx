import { useQuery } from '@tanstack/react-query'
import { Link, useSearch } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { api, messageOf, type Schemas, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { type Chart, type Desk, decimal, type Entry, fromGiga, GIGA, giga, type Space, useDesk } from '../lib/desk'
import { kubeSlug } from '../lib/draft'
import { ago, bytes, dateTime, known, plural } from '../lib/format'
import { Combo } from '../ui/Combo'
import { Copy, Dialog, Failure, Field, Page, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Diff, Objects } from './objects'

const VIEWS = {
  applications: 'Applications Helm',
  domaines: 'Domaines',
  espaces: 'Espaces de noms',
  acces: 'Accès limités',
  objets: 'Objets',
} as const
export type DeskView = keyof typeof VIEWS
export const isDeskView = (v: unknown): v is DeskView => typeof v === 'string' && v in VIEWS

export function KubeDesk() {
  const view = useLive((s) => s.view)
  const { vue = 'applications', objet } = useSearch({ from: '/app/kubernetes' })
  const linked = view?.orchestrators.some((o) => o.kind === 'kubernetes') ?? false
  const state = useDesk(linked)
  if (!view) return null
  if (!linked)
    return (
      <Page title="Kubernetes" intro="Aucun cluster n’est relié à Nexora.">
        <Link to="/orchestrateurs" className="btn main fit">
          Installer ou relier un cluster
        </Link>
      </Page>
    )
  const desk = state.data
  const refresh = () => state.refetch()
  return (
    <Page
      title="Kubernetes"
      intro="Ce qui n’existe que dans Kubernetes. Vos services se règlent toujours sur la carte."
    >
      <nav className="tabs" aria-label="Parties de Kubernetes">
        {(Object.keys(VIEWS) as DeskView[]).map((v) => (
          <Link key={v} to="/kubernetes" search={{ vue: v }} className={v === vue ? 'on' : undefined}>
            {VIEWS[v]}
          </Link>
        ))}
      </nav>
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {!desk && !state.isError && <p className="mute">Lecture du cluster.</p>}
      {desk && vue === 'applications' && <Charts desk={desk} refresh={refresh} />}
      {desk && vue === 'domaines' && <Entries desk={desk} view={view} refresh={refresh} />}
      {desk && vue === 'espaces' && <Spaces desk={desk} refresh={refresh} />}
      {desk && vue === 'acces' && <Accounts desk={desk} refresh={refresh} />}
      {desk && vue === 'objets' && <Objects key={objet} spaces={desk.spaces.map((s) => s.name)} wanted={objet} />}
    </Page>
  )
}

type PartProps = { desk: Desk; refresh: () => void }
const free = (desk: Desk) => desk.spaces.filter((s) => !s.system).map((s) => s.name)

// --- Applications Helm ---

const STATES: Record<Chart['state'], { label: string; tone: string }> = {
  working: { label: 'en cours', tone: 'warn' },
  ready: { label: 'installée', tone: 'good' },
  failed: { label: 'en échec', tone: 'bad' },
}

function Charts({ desk, refresh }: PartProps) {
  const [open, setOpen] = useState<{ chart?: Chart }>()
  const [drop, setDrop] = useState<Chart>()
  const close = () => {
    setOpen(undefined)
    setDrop(undefined)
    refresh()
  }
  return (
    <section>
      <div className="heading">
        <h2>Applications Helm</h2>
        {desk.helm && (
          <button type="button" className="btn small main" onClick={() => setOpen({})}>
            Installer une application
          </button>
        )}
      </div>
      <p className="mute">
        Helm installe en une fois une application prête à l’emploi, avec ses services, ses volumes et ses secrets.
      </p>
      {!desk.helm && (
        <p className="note calm">
          Ce cluster n’a pas le composant qui installe les applications Helm. K3s l’apporte. Les applications déjà là
          restent visibles.
        </p>
      )}
      <Table
        rows={desk.charts}
        id={(c) => `${c.space}/${c.name}`}
        empty="Aucune application Helm."
        columns={[
          {
            label: 'Application',
            cell: (c) => (
              <span>
                <b>{c.name}</b>
                <small className="mute">
                  {c.outside ? 'installée hors de Nexora' : c.chart}
                  {c.version && `, version ${c.version}`}
                </small>
              </span>
            ),
          },
          {
            label: 'Espace',
            width: '170px',
            cell: (c) => (
              <Link to="/" search={{ stack: c.space }}>
                {c.space}
              </Link>
            ),
          },
          {
            label: 'État',
            cell: (c) => (
              <span>
                <span className={`state ${STATES[c.state].tone}`}>{STATES[c.state].label}</span>
                {c.problem && <small className="bad">{c.problem}</small>}
              </span>
            ),
          },
          {
            label: 'Changée',
            width: '150px',
            cell: (c) => (known(c.updatedAt) ? ago(c.updatedAt) : <span className="mute">pas encore</span>),
          },
          {
            label: 'Actions',
            width: '210px',
            cell: (c) =>
              c.outside ? (
                <span className="mute">à gérer avec la commande helm</span>
              ) : (
                <span className="acts">
                  <button type="button" className="btn small" onClick={() => setOpen({ chart: c })}>
                    Modifier
                  </button>
                  <button type="button" className="btn small alert" onClick={() => setDrop(c)}>
                    Désinstaller
                  </button>
                </span>
              ),
          },
        ]}
      />
      {open && <ChartDialog desk={desk} chart={open.chart} onClose={close} />}
      {drop && <ChartDrop chart={drop} onClose={close} />}
    </section>
  )
}

function ChartDialog({ desk, chart: c, onClose }: { desk: Desk; chart?: Chart; onClose: () => void }) {
  const id = useId()
  const [repo, setRepo] = useState(c?.repo ?? '')
  const [asked, setAsked] = useState(c?.repo ?? '')
  const [chart, setChart] = useState(c?.chart ?? '')
  const [version, setVersion] = useState(c?.version ?? '')
  const [name, setName] = useState(c?.name ?? '')
  const [space, setSpace] = useState(c?.space ?? '')
  const [text, setText] = useState<string>()
  const [review, setReview] = useState(false)
  const oci = chart.startsWith('oci://')
  const shelf = useQuery({
    queryKey: ['shelf-helm', asked],
    enabled: Boolean(asked) && !oci,
    staleTime: 600_000,
    retry: false,
    queryFn: () => unwrap(api.GET('/api/desk/shelf', { params: { query: { repo: asked } } })),
  })
  const offer = shelf.data?.charts.find((x) => x.name === chart)
  const now = useQuery({
    queryKey: ['chart-values', c?.name],
    enabled: Boolean(c),
    gcTime: 0,
    queryFn: () => unwrap(api.GET('/api/desk/charts/{name}', { params: { path: { name: c?.name ?? '' } } })),
  })
  const [help, setHelp] = useState(false)
  const defaults = useQuery({
    queryKey: ['chart-defaults', asked, chart, version],
    enabled: help && Boolean(offer),
    staleTime: 600_000,
    retry: false,
    queryFn: () => unwrap(api.GET('/api/desk/shelf', { params: { query: { repo: asked, chart, version } } })),
  })
  const values = text ?? now.data?.text ?? ''
  const run = useSensitive({
    action: () =>
      unwrap(
        api.PUT('/api/desk/charts', {
          body: { name, space, repo: oci ? '' : repo.trim(), chart: chart.trim(), version, values, update: Boolean(c) },
        }),
      ),
    onDone: onClose,
  })
  if (review)
    return (
      <Dialog
        wide
        title={c ? `Modifier ${c.name}` : `Installer ${name}`}
        cancel="Corriger"
        onClose={() => setReview(false)}
        onSubmit={run.submit}
        actions={
          <button type="submit" className="btn main" disabled={run.pending}>
            {c ? 'Mettre à jour' : 'Installer'}
          </button>
        }
      >
        <dl>
          <dt>Application</dt>
          <dd className="mono">{chart}</dd>
          <dt>Version</dt>
          <dd>
            {version || 'la dernière'}
            {c && c.version !== version && `, au lieu de ${c.version || 'la dernière'}`}
          </dd>
          <dt>Espace de noms</dt>
          <dd>
            {space}
            {!desk.spaces.some((s) => s.name === space) && ', créé pour l’occasion'}
          </dd>
        </dl>
        {values !== (now.data?.text ?? '') ? (
          <Diff before={now.data?.text ?? ''} after={values} />
        ) : (
          <p className="mute">{values ? 'Vos réglages ne changent pas.' : 'Réglages d’origine de l’application.'}</p>
        )}
        <p className="note">
          C’est l’auteur de l’application qui décide de ce qu’elle crée, et elle s’installe avec tous les droits sur le
          cluster. N’installez que ce qui vient d’une source de confiance.
        </p>
        {c && <p className="mute">En cas d’échec, l’application reste comme elle est. Rien n’est désinstallé.</p>}
        {run.identity}
      </Dialog>
    )
  return (
    <Dialog
      wide
      title={c ? `Modifier ${c.name}` : 'Installer une application Helm'}
      onClose={onClose}
      onSubmit={() => setReview(true)}
      actions={
        <button type="submit" className="btn main" disabled={Boolean(c) && !now.data}>
          Voir l’aperçu
        </button>
      }
    >
      {!oci && (
        <Field
          label="Adresse du dépôt"
          type="url"
          required
          placeholder="https://charts.exemple.com"
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          onBlur={() => setAsked(repo.trim())}
          hint="La page de l’application l’indique, après « helm repo add ». Vous pouvez en chercher sur artifacthub.io."
        />
      )}
      <Failure>{shelf.isError && !oci && messageOf(shelf.error)}</Failure>
      <Combo
        label="Application"
        required
        value={chart}
        onChange={(v) => {
          if (!c && (!name || name === kubeSlug(chart))) setName(kubeSlug(v.split('/').at(-1) ?? ''))
          setChart(v)
          setVersion('')
        }}
        onOpen={() => setAsked(repo.trim())}
        options={shelf.data?.charts.map((x) => x.name) ?? []}
        note={shelf.isFetching ? 'Lecture du dépôt.' : undefined}
        hint={offer?.description || 'Ou une adresse complète, qui commence par oci://'}
      />
      <div className="two">
        <Combo
          label="Version"
          value={version}
          onChange={setVersion}
          options={offer?.versions.map((v) => v.version) ?? []}
          hint={
            offer?.versions.find((v) => v.version === version)?.app
              ? `Contient la version ${offer.versions.find((v) => v.version === version)?.app}`
              : 'Vide : la dernière au moment de l’installation'
          }
        />
        <Field
          label="Nom"
          required
          readOnly={Boolean(c)}
          maxLength={53}
          pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
          title="Minuscules, chiffres et tirets"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </div>
      {c ? (
        <Field label="Espace de noms" readOnly value={space} />
      ) : (
        <Combo
          label="Espace de noms"
          required
          maxLength={63}
          pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
          title="Minuscules, chiffres et tirets"
          value={space}
          onChange={setSpace}
          options={free(desk)}
          hint="Un nom nouveau crée un nouvel espace"
        />
      )}
      <Failure>{now.isError && messageOf(now.error)}</Failure>
      <div className="field">
        <label htmlFor={id}>Vos réglages, en YAML</label>
        <textarea
          id={id}
          className="mono paper"
          spellCheck={false}
          autoComplete="off"
          placeholder={'replicaCount: 1\nresources:\n  limits:\n    memory: 256Mi'}
          value={values}
          onChange={(e) => setText(e.target.value)}
        />
        <span>
          Seulement ce que vous changez. Laissez vide pour les réglages d’origine.
          {(now.data?.hidden ?? 0) > 0 && ' Une valeur « masqué par Nexora » est gardée telle quelle.'}
        </span>
      </div>
      {offer && (
        <details onToggle={(e) => setHelp(e.currentTarget.open)}>
          <summary>Voir tous les réglages possibles</summary>
          {defaults.isFetching && <p className="mute">Lecture de l’application.</p>}
          <Failure>{defaults.isError && messageOf(defaults.error)}</Failure>
          {defaults.data && <pre className="change">{defaults.data.values || 'Aucun réglage.'}</pre>}
        </details>
      )}
    </Dialog>
  )
}

function ChartDrop({ chart: c, onClose }: { chart: Chart; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const run = useSensitive({
    action: () => unwrap(api.DELETE('/api/desk/charts/{name}', { params: { path: { name: c.name } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Désinstaller ${c.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn alert" disabled={run.pending || typed !== c.name}>
          Désinstaller définitivement
        </button>
      }
    >
      <p>
        Helm retire tout ce que cette application a créé dans {c.space}, le plus souvent ses volumes et leurs données
        aussi.
      </p>
      <Field
        label={`Écrivez ${c.name} pour confirmer`}
        autoComplete="off"
        value={typed}
        onChange={(e) => setTyped(e.target.value)}
      />
      {run.identity}
    </Dialog>
  )
}

// --- Domaines ---

function Entries({ desk, view, refresh }: PartProps & { view: View }) {
  const [open, setOpen] = useState<{ entry?: Entry }>()
  const [drop, setDrop] = useState<Entry>()
  const close = () => {
    setOpen(undefined)
    setDrop(undefined)
    refresh()
  }
  const answers = view.sites.some((s) => s.open)
  return (
    <section>
      <div className="heading">
        <h2>Domaines</h2>
        {desk.fronts.length > 0 && (
          <button type="button" className="btn small main" onClick={() => setOpen({})}>
            Ajouter un domaine
          </button>
        )}
      </div>
      <p className="mute">
        Kubernetes peut répondre lui-même à un domaine, sans Nginx Proxy Manager. Si NPM tient les ports 80 et 443,
        publiez plutôt depuis la page <Link to="/domaines">Domaines</Link>.
      </p>
      {desk.fronts.length === 0 ? (
        <p className="note calm">
          Aucun composant de ce cluster ne répond aux domaines. Avec K3s, activez Traefik dans{' '}
          <Link to="/orchestrateurs">Orchestrateurs</Link>, « Ports publics ».
        </p>
      ) : (
        desk.entries.length > 0 &&
        !answers && (
          <p className="note">
            {desk.fronts.join(', ')} n’a pas de port public : ces domaines ne reçoivent pas encore de visiteurs.
          </p>
        )
      )}
      <Table
        rows={desk.entries}
        id={(e) => `${e.space}/${e.name}`}
        empty="Kubernetes ne répond à aucun domaine."
        columns={[
          {
            label: 'Domaine',
            cell: (e) => (
              <span>
                <b>{e.host || 'tous les domaines'}</b>
                <small className="mute">{e.cert ? `certificat ${e.cert}` : 'sans certificat à lui'}</small>
              </span>
            ),
          },
          {
            label: 'Mène à',
            cell: (e) => (
              <span className="mono">
                {e.paths.map((p) => (
                  <span key={p.path} className="row">
                    {p.path} : {p.service}:{p.port}
                  </span>
                ))}
              </span>
            ),
          },
          { label: 'Espace', width: '170px', cell: (e) => e.space },
          {
            label: 'Actions',
            width: '190px',
            cell: (e) => (
              <span className="acts">
                {e.custom ? (
                  <Link to="/kubernetes" search={{ vue: 'objets' }} className="btn small">
                    Voir dans Objets
                  </Link>
                ) : (
                  <button type="button" className="btn small" onClick={() => setOpen({ entry: e })}>
                    Modifier
                  </button>
                )}
                <button type="button" className="btn small alert" onClick={() => setDrop(e)}>
                  Retirer
                </button>
              </span>
            ),
          },
        ]}
      />
      {open && <EntryDialog desk={desk} view={view} entry={open.entry} onClose={close} />}
      {drop && <EntryDrop entry={drop} onClose={close} />}
    </section>
  )
}

type Way = { k: number; path: string; to: string }

function EntryDialog({
  desk,
  view,
  entry: e,
  onClose,
}: {
  desk: Desk
  view: View
  entry?: Entry
  onClose: () => void
}) {
  const id = useId()
  const [host, setHost] = useState(e?.host ?? '')
  const [cert, setCert] = useState(e?.cert ?? '')
  const [ways, setWays] = useState<Way[]>(
    e?.paths.map((p, k) => ({ k, path: p.path, to: `${e.space}/${p.service}:${p.port}` })) ?? [
      { k: 0, path: '/', to: '' },
    ],
  )
  const targets = [...new Set(view.doors.map((d) => `${d.name}:${d.port}`))].sort()
  const first = ways[0]?.to ?? ''
  const space = e?.space ?? first.split('/')[0] ?? ''
  const set = (k: number, change: Partial<Way>) => setWays((w) => w.map((x) => (x.k === k ? { ...x, ...change } : x)))
  const run = useSensitive({
    action: () =>
      unwrap(
        api.PUT('/api/desk/entries', {
          body: {
            space,
            name: e?.name ?? '',
            host: host.trim().toLowerCase(),
            cert,
            front: e ? e.front : (desk.fronts[0] ?? ''),
            paths: ways.map((w) => {
              const at = w.to.slice(w.to.indexOf('/') + 1)
              return { path: w.path, service: at.split(':')[0] ?? '', port: Number(at.split(':')[1]) }
            }),
          },
        }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={e ? `Modifier ${e.host}` : 'Ajouter un domaine'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {e ? 'Enregistrer' : 'Ajouter'}
        </button>
      }
    >
      <Field
        label="Domaine"
        required
        placeholder="site.exemple.com"
        value={host}
        onChange={(x) => setHost(x.target.value)}
        hint="Il doit déjà pointer vers votre serveur"
      />
      {ways.map((w, i) => (
        <div key={w.k} className="line ways2">
          <Field
            label="Chemin"
            required
            pattern="/.*"
            title="Commence par /"
            value={w.path}
            onChange={(x) => set(w.k, { path: x.target.value })}
          />
          <div className="field">
            <label htmlFor={`${id}-${w.k}`}>Service et port</label>
            <select id={`${id}-${w.k}`} required value={w.to} onChange={(x) => set(w.k, { to: x.target.value })}>
              <option value="">Choisir</option>
              {/* Une entrée ne mène qu'aux services de son espace. */}
              {targets
                .filter((t) => (i === 0 && !e) || t.startsWith(`${space}/`))
                .map((t) => (
                  <option key={t}>{t}</option>
                ))}
            </select>
          </div>
        </div>
      ))}
      <div className="acts">
        <button
          type="button"
          className="btn small"
          disabled={!space}
          onClick={() => setWays((w) => [...w, { k: Math.max(...w.map((x) => x.k)) + 1, path: '/', to: '' }])}
        >
          Ajouter un chemin
        </button>
        {ways.length > 1 && (
          <button type="button" className="btn small" onClick={() => setWays((w) => w.slice(0, -1))}>
            Retirer le dernier
          </button>
        )}
      </div>
      <div className="field">
        <label htmlFor={`${id}-c`}>Certificat</label>
        <select id={`${id}-c`} value={cert} onChange={(x) => setCert(x.target.value)}>
          <option value="">Celui de {desk.fronts[0] ?? 'Traefik'} par défaut</option>
          {desk.certs
            .filter((c) => c.space === space)
            .map((c) => (
              <option key={c.name}>{c.name}</option>
            ))}
        </select>
        <span>
          Celui par défaut n’est pas reconnu par les navigateurs. Pour le vôtre, créez un secret de type
          kubernetes.io/tls dans le même espace.
        </span>
      </div>
      {run.identity}
    </Dialog>
  )
}

function EntryDrop({ entry: e, onClose }: { entry: Entry; onClose: () => void }) {
  const run = useSensitive({
    action: () =>
      unwrap(api.DELETE('/api/desk/entries/{space}/{name}', { params: { path: { space: e.space, name: e.name } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Retirer ${e.host || e.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn alert" disabled={run.pending}>
          Retirer
        </button>
      }
    >
      <p>Kubernetes ne répondra plus à ce domaine. Les services qu’il montrait continuent de tourner.</p>
      {run.identity}
    </Dialog>
  )
}

// --- Espaces de noms ---

const WHAT: Record<Schemas['KubeUsage']['what'], { label: string; show: (n: number) => string }> = {
  cpu: {
    label: 'Processeur',
    show: (n) => `${(Math.round(n * 100) / 100).toLocaleString('fr')} ${n >= 2 ? 'cœurs' : 'cœur'}`,
  },
  memory: { label: 'Mémoire', show: bytes },
  pods: { label: 'Pods', show: String },
  storage: { label: 'Volumes', show: bytes },
}

function Spaces({ desk, refresh }: PartProps) {
  const [open, setOpen] = useState<Space>()
  const [adding, setAdding] = useState(false)
  const [drop, setDrop] = useState<Space>()
  const close = () => {
    setOpen(undefined)
    setAdding(false)
    setDrop(undefined)
    refresh()
  }
  return (
    <section>
      <div className="heading">
        <h2>Espaces de noms</h2>
        <button type="button" className="btn small" onClick={() => setAdding(true)}>
          Créer un espace
        </button>
      </div>
      <p className="mute">
        Un espace range ensemble des services, comme une stack. Un plafond empêche l’un d’eux de prendre toute la place
        du serveur.
      </p>
      <Table
        rows={desk.spaces.filter((s) => !s.system)}
        id={(s) => s.name}
        empty="Aucun espace de noms."
        columns={[
          {
            label: 'Espace',
            width: '220px',
            cell: (s) => (
              <span>
                <b>{s.name}</b>
                <small className="mute">{plural(s.pods, 'pod')}</small>
              </span>
            ),
          },
          {
            label: 'Plafonds',
            cell: (s) =>
              s.uses.length > 0 ? (
                <span className="gauges">
                  {s.uses.map((u) => (
                    <span key={u.what}>
                      {WHAT[u.what].label}{' '}
                      <span className="mute">
                        {WHAT[u.what].show(u.used)} sur {WHAT[u.what].show(u.limit)}
                      </span>
                      <meter min={0} max={u.limit} high={u.limit * 0.85} optimum={0} value={u.used} />
                    </span>
                  ))}
                </span>
              ) : (
                <span className="mute">
                  {s.others.length > 0 ? `posés par un autre outil (${s.others.join(', ')})` : 'aucun'}
                </span>
              ),
          },
          {
            label: 'Actions',
            width: '260px',
            cell: (s) => (
              <span className="acts">
                <button type="button" className="btn small" onClick={() => setOpen(s)}>
                  {s.quota ? 'Changer les plafonds' : 'Plafonner'}
                </button>
                {s.quota && (
                  <button type="button" className="btn small" onClick={() => setDrop(s)}>
                    Lever
                  </button>
                )}
              </span>
            ),
          },
        ]}
      />
      {adding && <SpaceDialog onClose={close} />}
      {open && <QuotaDialog space={open} onClose={close} />}
      {drop && <QuotaDrop space={drop} onClose={close} />}
    </section>
  )
}

function SpaceDialog({ onClose }: { onClose: () => void }) {
  const [name, setName] = useState('')
  const run = useSensitive({
    action: () => unwrap(api.POST('/api/desk/spaces/{space}', { params: { path: { space: name } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Créer un espace de noms"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          Créer
        </button>
      }
    >
      <Field
        label="Nom"
        required
        maxLength={63}
        pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
        title="Minuscules, chiffres et tirets"
        value={name}
        onChange={(e) => setName(e.target.value)}
      />
      {run.identity}
    </Dialog>
  )
}

function QuotaDialog({ space: s, onClose }: { space: Space; onClose: () => void }) {
  const q = s.quota
  const [cpus, setCpus] = useState(q?.cpus ? String(q.cpus) : '')
  const [memory, setMemory] = useState(giga(q?.memoryBytes ?? 0))
  const [pods, setPods] = useState(q?.pods ? String(q.pods) : '')
  const [storage, setStorage] = useState(giga(q?.storageBytes ?? 0))
  const [each, setEach] = useState(String(q?.eachCpus || 0.5))
  const [eachMemory, setEachMemory] = useState(giga(q?.eachMemory || GIGA / 4))
  const run = useSensitive({
    action: () =>
      unwrap(
        api.PUT('/api/desk/quotas', {
          body: {
            space: s.name,
            cpus: decimal(cpus),
            memoryBytes: fromGiga(memory),
            pods: Number(pods || 0),
            storageBytes: fromGiga(storage),
            eachCpus: decimal(cpus) ? decimal(each) : 0,
            eachMemory: fromGiga(memory) ? fromGiga(eachMemory) : 0,
          },
        }),
      ),
    onDone: onClose,
  })
  const number = { inputMode: 'decimal' as const, pattern: '[0-9]+([.,][0-9]+)?', title: 'Un nombre, comme 2 ou 0,5' }
  return (
    <Dialog
      title={`Plafonner ${s.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          Appliquer
        </button>
      }
    >
      <p>Laissez vide ce que vous ne voulez pas plafonner.</p>
      <div className="two">
        <Field label="Processeur, en cœurs" {...number} value={cpus} onChange={(e) => setCpus(e.target.value)} />
        <Field label="Mémoire, en Go" {...number} value={memory} onChange={(e) => setMemory(e.target.value)} />
        <Field
          label="Nombre de pods"
          inputMode="numeric"
          pattern="[0-9]+"
          title="Un nombre entier"
          value={pods}
          onChange={(e) => setPods(e.target.value)}
        />
        <Field label="Volumes, en Go" {...number} value={storage} onChange={(e) => setStorage(e.target.value)} />
      </div>
      {(cpus || memory) && (
        <>
          <p className="mute">
            Un service sans limite à lui reçoit cette part, sans quoi Kubernetes refuserait de le lancer.
          </p>
          <div className="two">
            {cpus && (
              <Field
                label="Part de processeur"
                required
                {...number}
                value={each}
                onChange={(e) => setEach(e.target.value)}
              />
            )}
            {memory && (
              <Field
                label="Part de mémoire, en Go"
                required
                {...number}
                value={eachMemory}
                onChange={(e) => setEachMemory(e.target.value)}
              />
            )}
          </div>
        </>
      )}
      {s.pods > 0 && (
        <p className="note">
          Les pods déjà lancés continuent. À leur prochain redémarrage, ceux qui ne tiennent plus dans le plafond ne
          repartiront pas : gardez de la marge.
        </p>
      )}
      {run.identity}
    </Dialog>
  )
}

function QuotaDrop({ space: s, onClose }: { space: Space; onClose: () => void }) {
  const run = useSensitive({
    action: () => unwrap(api.DELETE('/api/desk/quotas/{space}', { params: { path: { space: s.name } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Lever les plafonds de ${s.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          Lever les plafonds
        </button>
      }
    >
      <p>Ses services pourront de nouveau prendre toute la place libre du serveur.</p>
      {run.identity}
    </Dialog>
  )
}

// --- Accès limités ---

const RIGHTS = {
  view: { label: 'Lecture', text: 'Voit les services et leurs logs, sans les secrets.' },
  edit: { label: 'Modification', text: 'Crée, modifie et supprime des services, et lit leurs secrets.' },
  admin: { label: 'Administration', text: 'Comme la modification, et peut donner des droits à d’autres.' },
} as const

function Accounts({ desk, refresh }: PartProps) {
  const [open, setOpen] = useState<{ account?: Desk['accounts'][number] }>()
  const [drop, setDrop] = useState<Desk['accounts'][number]>()
  const close = () => {
    setOpen(undefined)
    setDrop(undefined)
    refresh()
  }
  const past = (iso: string) => known(iso) && new Date(iso).getTime() < Date.now()
  return (
    <section>
      <div className="heading">
        <h2>Accès limités</h2>
        <button type="button" className="btn small main" onClick={() => setOpen({})}>
          Donner un accès
        </button>
      </div>
      <p className="mute">
        Un fichier pour kubectl, réservé à une personne ou à un outil, avec une date de fin. Nexora n’en garde pas de
        copie.
      </p>
      <Table
        rows={desk.accounts}
        id={(a) => `${a.space}/${a.name}`}
        empty="Aucun accès donné."
        columns={[
          { label: 'Nom', cell: (a) => <b>{a.name}</b> },
          { label: 'Droits', cell: (a) => RIGHTS[a.right]?.label ?? a.right },
          { label: 'Sur', cell: (a) => a.space || 'tout le cluster' },
          {
            label: 'Jusqu’au',
            cell: (a) => (
              <span className={past(a.until) ? 'bad' : undefined}>{known(a.until) ? dateTime(a.until) : ''}</span>
            ),
          },
          {
            label: 'Actions',
            width: '210px',
            cell: (a) => (
              <span className="acts">
                <button type="button" className="btn small" onClick={() => setOpen({ account: a })}>
                  Renouveler
                </button>
                <button type="button" className="btn small alert" onClick={() => setDrop(a)}>
                  Couper
                </button>
              </span>
            ),
          },
        ]}
      />
      {open && <AccountDialog desk={desk} account={open.account} onClose={close} />}
      {drop && <AccountDrop account={drop} onClose={close} />}
    </section>
  )
}

function AccountDialog({
  desk,
  account: a,
  onClose,
}: {
  desk: Desk
  account?: Desk['accounts'][number]
  onClose: () => void
}) {
  const id = useId()
  const [name, setName] = useState(a?.name ?? '')
  const [space, setSpace] = useState(a?.space ?? free(desk)[0] ?? '')
  const [right, setRight] = useState<keyof typeof RIGHTS>(a?.right ?? 'view')
  const [days, setDays] = useState('90')
  const [pass, setPass] = useState<Schemas['KubePass']>()
  const run = useSensitive({
    action: async () =>
      setPass(
        await unwrap(
          api.POST('/api/desk/accounts', { body: { name, space, right, days: Number(days), renew: Boolean(a) } }),
        ),
      ),
    onDone: () => {},
  })
  if (pass)
    return (
      <Dialog
        wide
        title={`Accès de ${name}`}
        cancel="Fermer"
        onClose={onClose}
        onSubmit={onClose}
        actions={<Copy text={pass.text} label="Copier le fichier" />}
      >
        <p>
          Copiez ce fichier maintenant, il ne sera plus affiché. Il marche jusqu’au {dateTime(pass.until)} et se range
          dans <span className="mono">~/.kube/config</span>.
        </p>
        <pre className="change">{pass.text}</pre>
        {pass.tunnel && (
          <>
            <p>
              L’API de Kubernetes reste fermée à Internet. Cette personne ouvre d’abord une passerelle, il lui faut donc
              aussi un accès SSH au serveur :
            </p>
            <p className="mono">ssh -N -L 6443:127.0.0.1:6443 utilisateur@serveur</p>
          </>
        )}
      </Dialog>
    )
  return (
    <Dialog
      title={a ? `Renouveler l’accès de ${a.name}` : 'Donner un accès'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {a ? 'Renouveler' : 'Donner l’accès'}
        </button>
      }
    >
      {a ? (
        <p>Un nouveau fichier est créé avec les mêmes droits. L’ancien marche jusqu’à sa propre date de fin.</p>
      ) : (
        <>
          <Field
            label="Pour qui"
            required
            maxLength={42}
            pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?"
            title="Minuscules, chiffres et tirets"
            value={name}
            onChange={(e) => setName(e.target.value)}
            hint="Une personne ou un outil, comme « camille » ou « github »"
          />
          <div className="field">
            <label htmlFor={id}>Sur</label>
            <select id={id} value={space} onChange={(e) => setSpace(e.target.value)}>
              {free(desk).map((s) => (
                <option key={s} value={s}>
                  Espace {s}
                </option>
              ))}
              <option value="">Tout le cluster</option>
            </select>
          </div>
          <fieldset className="checks ways whole">
            <legend>Droits</legend>
            {(Object.keys(RIGHTS) as (keyof typeof RIGHTS)[]).map((r) => (
              <label key={r} className="check">
                <input type="radio" name="right" checked={right === r} onChange={() => setRight(r)} />
                <span>
                  {RIGHTS[r].label}
                  <small className="mute">{RIGHTS[r].text}</small>
                </span>
              </label>
            ))}
          </fieldset>
          {right !== 'view' && (
            <p className="note">
              Qui peut créer un service peut aussi lui donner accès aux dossiers du serveur. Réservez ces droits à une
              personne de confiance.
            </p>
          )}
        </>
      )}
      <Field
        label="Durée, en jours"
        type="number"
        min={1}
        max={365}
        required
        value={days}
        onChange={(e) => setDays(e.target.value)}
      />
      {run.identity}
    </Dialog>
  )
}

function AccountDrop({ account: a, onClose }: { account: Desk['accounts'][number]; onClose: () => void }) {
  const run = useSensitive({
    action: () =>
      unwrap(
        api.DELETE('/api/desk/accounts/{name}', { params: { path: { name: a.name }, query: { space: a.space } } }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Couper l’accès de ${a.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn alert" disabled={run.pending}>
          Couper l’accès
        </button>
      }
    >
      <p>Tous les fichiers donnés sous ce nom cessent de marcher aussitôt.</p>
      {run.identity}
    </Dialog>
  )
}
