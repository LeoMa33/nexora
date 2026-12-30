import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { plural } from '../lib/format'
import { calmNetwork, covers, exposed, isDatabase, isNPM, isOwn } from '../lib/infra'
import { Dialog, Failure, Field, Page, ServiceLogo, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Effects, send } from './manage'

type State = components['schemas']['ProxyDomains']
type Domain = State['domains'][number]
type Certificate = State['certificates'][number]

const route = getRouteApi('/app/domaines')
const DAY = 86_400_000
const daysLeft = (c: Certificate) => Math.floor((Date.parse(c.expires) - Date.now()) / DAY)

/** Les domaines de Nginx Proxy Manager, et de quoi en ajouter. */
export function Domains() {
  const view = useLive((s) => s.view)
  const { service } = route.useSearch()
  const [picked, pick] = useState('')
  if (!view) return null
  const list = view.services.filter(isNPM)
  const npm = list.find((s) => s.id === picked) ?? list.find((s) => s.running > 0) ?? list[0]
  if (!npm)
    return (
      <Page title="Domaines" intro="Nexora règle les domaines à travers Nginx Proxy Manager.">
        <p className="empty">Aucun Nginx Proxy Manager ne tourne sur vos serveurs.</p>
      </Page>
    )
  return (
    <Board
      key={npm.id}
      view={view}
      npm={npm}
      asked={service}
      picker={
        list.length > 1 && (
          <select aria-label="Nginx Proxy Manager" value={npm.id} onChange={(e) => pick(e.target.value)}>
            {list.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
          </select>
        )
      }
    />
  )
}

function Board({ view, npm, asked, picker }: { view: View; npm: Service; asked?: string; picker: React.ReactNode }) {
  const queries = useQueryClient()
  const go = route.useNavigate()
  const [adding, setAdding] = useState(false)
  const [dropping, setDropping] = useState<Domain>()
  const path = { params: { path: { id: npm.id } } }
  const state = useQuery({
    queryKey: ['npm', npm.id],
    queryFn: () => unwrap(api.GET('/api/npm/{id}/domains', path)),
    refetchInterval: (q) => (q.state.data?.connected ? 30_000 : false),
  })
  const refresh = () => queries.invalidateQueries({ queryKey: ['npm', npm.id] })
  const leave = useMutation({
    mutationFn: () => unwrap(api.DELETE('/api/npm/{id}/login', path)),
    onSuccess: refresh,
  })
  const data = state.data
  const target = view.services.find((s) => s.id === asked)
  const close = () => {
    setAdding(false)
    if (asked) go({ search: {}, replace: true })
  }
  if (!data?.connected)
    return (
      <Page
        title={target ? `Publier ${target.shortName}` : 'Domaines'}
        intro={`Les domaines passent par ${npm.name}. Connectez Nexora à ce Nginx Proxy Manager pour les régler d’ici.`}
        aside={picker}
      >
        <Failure>{state.isError && messageOf(state.error)}</Failure>
        {data && <Connect npm={npm} onDone={refresh} />}
      </Page>
    )
  return (
    <Page
      title="Domaines"
      intro={`${plural(data.domains.length, 'domaine')} dans ${npm.name}.`}
      aside={
        <span className="acts">
          {picker}
          <button type="button" className="btn" disabled={leave.isPending} onClick={() => leave.mutate()}>
            Oublier l’accès
          </button>
          <button type="button" className="btn main" onClick={() => setAdding(true)}>
            Ajouter un domaine
          </button>
        </span>
      }
    >
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      <Table
        rows={data.domains}
        id={(d) => String(d.id)}
        empty="Aucun domaine pour l’instant."
        columns={[
          {
            label: 'Domaine',
            width: '32%',
            cell: (d) =>
              d.names.map((n) =>
                n.startsWith('*') ? (
                  <div key={n}>{n}</div>
                ) : (
                  <div key={n}>
                    <a href={`${d.certificate ? 'https' : 'http'}://${n}`} target="_blank" rel="noreferrer">
                      {n}
                    </a>
                  </div>
                ),
              ),
          },
          { label: 'Envoyé vers', width: '26%', cell: (d) => <Target view={view} npm={npm} domain={d} /> },
          { label: 'Certificat', width: '20%', cell: (d) => <Seal domain={d} list={data.certificates} /> },
          {
            label: 'État',
            width: '12%',
            cell: (d) =>
              !d.enabled ? (
                <span className="state idle">Désactivé</span>
              ) : d.error ? (
                <span className="state bad" title={d.error}>
                  En erreur
                </span>
              ) : (
                <span className="state good">En service</span>
              ),
          },
          {
            label: 'Actions',
            width: '110px',
            cell: (d) => (
              <button
                type="button"
                className="btn small alert"
                aria-label={`Supprimer ${d.names[0]}`}
                onClick={() => setDropping(d)}
              >
                Supprimer
              </button>
            ),
          },
        ]}
      />
      {(adding || target) && (
        <AddDialog
          key={target?.id}
          view={view}
          npm={npm}
          state={data}
          asked={target}
          onClose={close}
          onDone={() => {
            refresh()
            close()
          }}
        />
      )}
      {dropping && (
        <DropDialog
          npm={npm}
          domain={dropping}
          onClose={() => setDropping(undefined)}
          onDone={() => {
            refresh()
            setDropping(undefined)
          }}
        />
      )}
    </Page>
  )
}

function Target({ view, npm, domain }: { view: View; npm: Service; domain: Domain }) {
  // Une adresse du serveur mène à un service par son port ouvert : la carte le sait.
  const link = view.links.find((l) => l.from === npm.id && domain.names.some((n) => l.entries.includes(n)))
  const s = view.services.find((x) => x.id === (domain.service || link?.to))
  if (!s)
    return (
      <span className="mono">
        {domain.host}:{domain.port}
      </span>
    )
  return (
    <span className="cell">
      <ServiceLogo service={s} size={30} />
      <span>
        <Link to="/" search={{ service: s.id }}>
          {s.name}
        </Link>
        <small className="mute">port {domain.port}</small>
      </span>
    </span>
  )
}

function Seal({ domain, list }: { domain: Domain; list: Certificate[] }) {
  const c = list.find((x) => x.id === domain.certificate)
  if (!c) return <span className="state warn">Sans HTTPS</span>
  const days = daysLeft(c)
  // Let's Encrypt se renouvelle 30 jours avant la fin : en dessous, il y a un problème.
  const late = days < (c.provider === 'letsencrypt' ? 20 : 14)
  return (
    <span>
      <span className={`state ${days < 0 ? 'bad' : late ? 'warn' : 'good'}`}>
        {days < 0 ? 'Expiré' : `Valable ${plural(days, 'jour')}`}
      </span>
      <small className="mute">{c.provider === 'letsencrypt' ? 'Let’s Encrypt' : c.label}</small>
    </span>
  )
}

function Connect({ npm, onDone }: { npm: Service; onDone: () => void }) {
  const [identity, setIdentity] = useState('')
  const [secret, setSecret] = useState('')
  const [code, setCode] = useState('')
  const [needCode, setNeedCode] = useState(false)
  const run = useSensitive({
    action: async () => {
      const r = await unwrap(
        api.POST('/api/npm/{id}/login', {
          params: { path: { id: npm.id } },
          body: { identity: identity.trim(), secret, code: code || undefined },
        }),
      )
      setNeedCode(r.needCode)
      if (!r.needCode) onDone()
    },
    onDone: () => {},
  })
  return (
    <form
      className="import narrow"
      onSubmit={(e) => {
        e.preventDefault()
        run.submit()
      }}
    >
      <section className="block">
        <Field
          label="Adresse e-mail du compte NPM"
          type="email"
          autoComplete="off"
          required
          value={identity}
          onChange={(e) => setIdentity(e.target.value)}
        />
        <Field
          label="Mot de passe du compte NPM"
          type="password"
          autoComplete="off"
          required
          value={secret}
          onChange={(e) => setSecret(e.target.value)}
        />
        {needCode && (
          <Field
            label="Code à 6 chiffres de NPM"
            inputMode="numeric"
            autoComplete="off"
            required
            autoFocus
            value={code}
            onChange={(e) => setCode(e.target.value)}
          />
        )}
        <p className="mute">
          Nexora ne garde pas ce mot de passe. Il l’échange contre un accès temporaire, gardé en mémoire et perdu à son
          redémarrage.
        </p>
      </section>
      {run.identity}
      <button type="submit" className="btn main" disabled={run.pending}>
        {run.pending ? 'Connexion' : 'Connecter'}
      </button>
    </form>
  )
}

const NEW = -1
const splitNames = (text: string) =>
  text
    .toLowerCase()
    .split(/[\s,;]+/)
    .filter(Boolean)

/** Le domaine parent le plus utilisé, pour proposer un nom. */
function parentOf(domains: Domain[]): string {
  const count = new Map<string, number>()
  for (const n of domains.flatMap((d) => d.names)) {
    const parent = n.split('.').slice(1).join('.')
    if (parent.includes('.')) count.set(parent, (count.get(parent) ?? 0) + 1)
  }
  return [...count].sort((a, b) => b[1] - a[1])[0]?.[0] ?? 'exemple.fr'
}

function AddDialog({
  view,
  npm,
  state,
  asked,
  onClose,
  onDone,
}: {
  view: View
  npm: Service
  state: State
  asked?: Service
  onClose: () => void
  onDone: () => void
}) {
  const ids = [useId(), useId(), useId(), useId(), useId()] as const
  const [target, setTarget] = useState(asked?.id ?? '')
  const [text, setText] = useState('')
  const [typed, setTyped] = useState<string>()
  const [scheme, setScheme] = useState<'http' | 'https'>()
  const [choice, setChoice] = useState<number>()
  const [list, setList] = useState(0)
  const overlap = useState<string[]>([])
  const s = view.services.find((x) => x.id === target)
  const services = view.services.filter((x) => !isOwn(x) && !isNPM(x))

  const ports = s ? [...new Set([...s.ports.map((p) => p.target), ...s.exposes])] : []
  const port = typed ?? String(ports[0] ?? '')
  const way = scheme ?? (/^(443|8443|9443)$/.test(port) ? 'https' : 'http')
  const names = splitNames(text)
  const fitting = state.certificates.filter(
    (c) => names.length > 0 && daysLeft(c) >= 0 && names.every((n) => covers(c.names, n)),
  )
  const certificate =
    choice !== undefined && (choice <= 0 || fitting.some((c) => c.id === choice)) ? choice : (fitting[0]?.id ?? NEW)

  const shared = s?.networks.some((n) => npm.networks.includes(n))
  const calm = s && !shared ? calmNetwork(view, npm, s) : undefined
  const open = s && exposed(s).find((p) => p.target === Number(port))
  const run = useSensitive({
    action: async () => {
      if (!s) return
      if (calm) await send(view, { network: calm.id, add: [s], remove: [], overlap: overlap[0] })
      await unwrap(
        api.POST('/api/npm/{id}/domains', {
          params: { path: { id: npm.id } },
          body: { service: s.id, names, port: Number(port), scheme: way, certificate, list },
        }),
      )
    },
    onDone,
  })
  return (
    <Dialog
      title={asked ? `Publier ${asked.name}` : 'Ajouter un domaine'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={!s || (!shared && !calm) || run.pending}>
          {run.pending ? (certificate === NEW ? 'Certificat en cours' : 'En cours') : 'Créer le domaine'}
        </button>
      }
    >
      {!asked && (
        <div className="field">
          <label htmlFor={ids[0]}>Service à publier</label>
          <select
            id={ids[0]}
            required
            value={target}
            onChange={(e) => {
              setTarget(e.target.value)
              setTyped(undefined)
              setScheme(undefined)
            }}
          >
            <option value="">Choisir un service</option>
            {services.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name}
              </option>
            ))}
          </select>
        </div>
      )}
      <Field
        label="Domaine"
        required
        autoComplete="off"
        spellCheck={false}
        placeholder={`${s?.shortName ?? 'app'}.${parentOf(state.domains)}`}
        value={text}
        onChange={(e) => setText(e.target.value)}
        hint="Il doit déjà pointer vers ce serveur. Séparez plusieurs domaines par une virgule."
      />
      <div className="pair">
        <Field
          label="Port du service"
          inputMode="numeric"
          required
          pattern="[0-9]{1,5}"
          title="Un nombre entre 1 et 65535"
          list={ids[1]}
          value={port}
          onChange={(e) => setTyped(e.target.value)}
          hint={
            ports.length > 0 ? `Annoncé par l’image : ${ports.join(', ')}` : 'Celui où il écoute dans son conteneur'
          }
        />
        <datalist id={ids[1]}>
          {ports.map((p) => (
            <option key={p} value={p} />
          ))}
        </datalist>
        <div className="field">
          <label htmlFor={ids[2]}>Protocole du service</label>
          <select id={ids[2]} value={way} onChange={(e) => setScheme(e.target.value === 'https' ? 'https' : 'http')}>
            <option value="http">http</option>
            <option value="https">https</option>
          </select>
        </div>
      </div>
      <div className="field">
        <label htmlFor={ids[3]}>Certificat</label>
        <select id={ids[3]} value={certificate} onChange={(e) => setChoice(Number(e.target.value))}>
          {fitting.map((c) => (
            <option key={c.id} value={c.id}>
              {`${c.label || c.names.join(', ')}, encore ${plural(daysLeft(c), 'jour')}`}
            </option>
          ))}
          <option value={NEW}>Nouveau certificat Let’s Encrypt</option>
          <option value={0}>Aucun, sans HTTPS</option>
        </select>
        <span>
          {certificate === NEW
            ? 'Demandé avant de créer le domaine, en une minute environ. NPM le renouvelle ensuite.'
            : certificate === 0
              ? 'Les mots de passe et les pages circuleront en clair.'
              : 'Ce certificat couvre déjà le domaine.'}
        </span>
      </div>
      {state.lists.length > 0 && (
        <div className="field">
          <label htmlFor={ids[4]}>Qui peut entrer</label>
          <select id={ids[4]} value={list} onChange={(e) => setList(Number(e.target.value))}>
            <option value={0}>Tout le monde</option>
            {state.lists.map((l) => (
              <option key={l.id} value={l.id}>
                {`Liste d’accès ${l.name}`}
              </option>
            ))}
          </select>
        </div>
      )}
      {s && isDatabase(s) && (
        <div className="failure soft">
          <b>{s.name} est une base de données</b>
          <p>Un domaine ne sert qu’à un site. Reliez plutôt la base à l’application qui l’utilise.</p>
        </div>
      )}
      {open && (
        <div className="failure soft">
          <b>Le port {open.published} reste ouvert à tout Internet</b>
          <p>
            Il permet de joindre {s.shortName} sans passer par le domaine ni par HTTPS. Une fois le domaine créé, fermez
            ce port.
          </p>
        </div>
      )}
      {s && calm && (
        <>
          <p>
            {s.name} rejoindra le réseau <b>{calm.name}</b>, où {npm.shortName} est déjà.
          </p>
          <Effects add={[s]} remove={[]} overlap={overlap} />
        </>
      )}
      {s && !shared && !calm && (
        <p className="failure">
          {npm.name} et {s.name} n’ont pas de réseau commun, et {s.name} ne peut rejoindre aucun de ceux de{' '}
          {npm.shortName}. Reliez-les d’abord depuis la carte.
        </p>
      )}
      {run.identity}
    </Dialog>
  )
}

function DropDialog({
  npm,
  domain,
  onClose,
  onDone,
}: {
  npm: Service
  domain: Domain
  onClose: () => void
  onDone: () => void
}) {
  const name = domain.names.join(', ')
  const run = useSensitive({
    action: () =>
      unwrap(
        api.DELETE('/api/npm/{id}/domains/{domain}', {
          params: { path: { id: npm.id, domain: domain.id }, query: { name: name.slice(0, 300) } },
        }),
      ),
    onDone,
  })
  return (
    <Dialog
      title={`Supprimer ${domain.names[0]}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn alert" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Supprimer le domaine'}
        </button>
      }
    >
      <p>
        {name} ne mènera plus à {domain.host}. Le service continue de tourner, et le certificat reste dans NPM.
      </p>
      {run.identity}
    </Dialog>
  )
}
