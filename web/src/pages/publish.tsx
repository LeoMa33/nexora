import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useId, useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import type { components } from '../api/schema'
import { plural } from '../lib/format'
import { calmNetwork, covers, exposed, isDatabase, isKube, isNPM, linkable, portsOf } from '../lib/infra'
import { keepersOf } from '../lib/moves'
import { Dialog, Failure, Field } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Effects, freeName, send } from './manage'

export type NPMState = components['schemas']['ProxyDomains']
export type Domain = NPMState['domains'][number]
export type Certificate = NPMState['certificates'][number]

const DAY = 86_400_000
export const daysLeft = (c: Certificate) => Math.floor((Date.parse(c.expires) - Date.now()) / DAY)
/** Let's Encrypt se renouvelle 30 jours avant la fin : en dessous, il y a un problème. */
export const expiresSoon = (c: Certificate) => daysLeft(c) < (c.provider === 'letsencrypt' ? 20 : 14)

export function useNPM(npm: Service | undefined) {
  const queries = useQueryClient()
  const state = useQuery({
    queryKey: ['npm', npm?.id],
    enabled: npm !== undefined,
    queryFn: () => unwrap(api.GET('/api/npm/{id}/domains', { params: { path: { id: npm?.id ?? '' } } })),
    refetchInterval: (q) => (q.state.data?.connected ? 30_000 : false),
  })
  return { state, refresh: () => queries.invalidateQueries({ queryKey: ['npm', npm?.id] }) }
}

/** Le service qu'un domaine publie. Une adresse du serveur y mène par son port ouvert : la carte le sait. */
export const targetOf = (view: View, npm: Service, d: Domain) =>
  d.service || view.links.find((l) => l.from === npm.id && d.names.some((n) => l.entries.includes(n)))?.to || ''

/** Le NPM à proposer pour un service : celui qui le joint déjà, sinon le premier en marche. */
export function npmFor(view: View, s?: Service): Service | undefined {
  const list = keepersOf(view)
  return (
    list.find((n) => s && view.links.some((l) => l.from === n.id && l.to === s.id)) ??
    list.find((n) => n.running > 0) ??
    list[0]
  )
}

/** Le compte de NPM, à saisir une fois par démarrage de Nexora. */
export function useConnect(npm: Service, onDone: () => void) {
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
  const fields = (
    <>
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
    </>
  )
  return { ...run, fields }
}

/** Demande d'abord l'accès à NPM quand il manque, dans la même fenêtre. */
function WithNPM({
  npm,
  title,
  onClose,
  extra,
  children,
}: {
  npm: Service
  title: string
  onClose: () => void
  extra?: ReactNode
  children: (state: NPMState, done: () => void) => ReactNode
}) {
  const { state, refresh } = useNPM(npm)
  const login = useConnect(npm, refresh)
  if (state.data?.connected)
    return children(state.data, () => {
      refresh()
      onClose()
    })
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={login.submit}
      actions={
        <button type="submit" className="btn main" disabled={!state.data || login.pending}>
          {login.pending ? 'Connexion' : 'Connecter et continuer'}
        </button>
      }
    >
      {state.isPending && <p className="mute">Lecture de {npm.name}.</p>}
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {state.data && (
        <>
          <p>
            Les domaines passent par <b>{npm.name}</b>. Connectez Nexora à ce Nginx Proxy Manager pour les régler d’ici.
          </p>
          {login.fields}
          {extra}
          {login.identity}
        </>
      )}
    </Dialog>
  )
}

type Asked = {
  view: View
  npm: Service
  /** Le service à publier, s'il est déjà choisi. */
  service?: Service
  /** Un des noms du domaine à modifier. */
  name?: string
  onClose: () => void
  /** Relier à NPM sans créer de domaine. */
  onPlain?: () => void
}

/** Publie un service sur un domaine, ou modifie un domaine existant. */
export function PublishDialog(p: Asked) {
  const title = p.name ? `Modifier ${p.name}` : p.service ? `Publier ${p.service.name}` : 'Publier un service'
  const plain = p.onPlain && (
    <p>
      <button type="button" className="btn small" onClick={p.onPlain}>
        Relier sans domaine
      </button>
    </p>
  )
  return (
    <WithNPM npm={p.npm} title={title} onClose={p.onClose} extra={plain}>
      {(state, done) => <DomainForm {...p} title={title} state={state} plain={plain} onDone={done} />}
    </WithNPM>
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

function DomainForm({
  view,
  npm,
  service: asked,
  name,
  title,
  state,
  plain,
  onClose,
  onDone,
}: Asked & { title: string; state: NPMState; plain: ReactNode; onDone: () => void }) {
  const ids = [useId(), useId(), useId(), useId(), useId()] as const
  // Figer le domaine : la liste se relit toutes les 30 secondes.
  const [domain] = useState(() => state.domains.find((d) => name && d.names.includes(name)))
  const origin = domain ? targetOf(view, npm, domain) : ''
  const [target, setTarget] = useState(domain ? origin : (asked?.id ?? ''))
  const [text, setText] = useState(domain?.names.join(', ') ?? '')
  const [typed, setTyped] = useState<string | undefined>(domain && String(domain.port))
  const [scheme, setScheme] = useState<'http' | 'https' | undefined>(
    domain && (domain.scheme === 'https' ? 'https' : 'http'),
  )
  const [choice, setChoice] = useState<number | undefined>(domain?.certificate)
  const [list, setList] = useState(domain?.list ?? 0)
  const [options, setOptions] = useState({
    forced: domain && domain.certificate > 0 ? domain.forced : true,
    hsts: domain?.hsts ?? false,
    websocket: domain?.websocket ?? true,
  })
  const overlap = useState<string[]>([])
  // Une destination inchangée garde l'adresse que NPM utilise déjà.
  const kept = domain !== undefined && target === origin
  const s = view.services.find((x) => x.id === target)
  const services = view.services.filter((x) => linkable(x) && !isNPM(x))

  const ports = portsOf(s)
  const port = typed ?? String(ports[0] ?? '')
  const way = scheme ?? (/^(443|8443|9443)$/.test(port) ? 'https' : 'http')
  const names = splitNames(text)
  const fits = (c: Certificate) => names.length > 0 && names.every((n) => covers(c.names, n))
  const certificates = [...state.certificates].sort(
    (a, b) => Number(fits(b)) - Number(fits(a)) || daysLeft(b) - daysLeft(a),
  )
  const best = certificates.find((c) => fits(c) && daysLeft(c) >= 0)
  const certificate = choice ?? best?.id ?? NEW
  const picked = state.certificates.find((c) => c.id === certificate)

  // Kubernetes se joint par une adresse fixe du serveur, sans réseau commun.
  const cluster = s !== undefined && !kept && isKube(s)
  const door = view.doors.find((d) => d.service === s?.id && [d.port, d.target].includes(Number(port)))
  const shared = kept || cluster || s?.networks.some((n) => npm.networks.includes(n))
  const calm = s && !shared ? calmNetwork(view, npm, s) : undefined
  const fresh = s && !shared && !calm ? freeName(view, `${s.shortName}_${npm.shortName}`) : undefined
  const joining = s && calm ? [s] : s && fresh ? [s, npm] : []
  const open = s && !kept && exposed(s).find((p) => p.target === Number(port))
  const run = useSensitive({
    action: async () => {
      if (!s && !kept) return
      if (joining.length > 0)
        await send(view, {
          link: { kind: 'link', from: npm.id, to: s?.id },
          network: calm?.id,
          create: fresh,
          add: joining,
          remove: [],
          overlap: overlap[0],
        })
      const body = {
        service: kept ? '' : target,
        names,
        port: Number(port),
        scheme: way,
        certificate,
        list,
        ...options,
      }
      const path = { id: npm.id }
      await unwrap(
        domain
          ? api.PUT('/api/npm/{id}/domains/{domain}', { params: { path: { ...path, domain: domain.id } }, body })
          : api.POST('/api/npm/{id}/domains', { params: { path }, body }),
      )
    },
    onDone,
  })
  const option = (key: keyof typeof options, label: string, note: string, disabled = false) => (
    <label className="check">
      <input
        type="checkbox"
        disabled={disabled}
        checked={options[key] && !disabled}
        onChange={(e) => setOptions((o) => ({ ...o, [key]: e.target.checked }))}
      />
      <span>
        {label}
        <small className="mute">{note}</small>
      </span>
    </label>
  )
  if (name && !domain)
    return (
      <Dialog title={title} onClose={onClose} onSubmit={onClose} actions={null} cancel="Fermer">
        <p>Ce domaine n’est plus dans {npm.name}.</p>
      </Dialog>
    )
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={(!s && !kept) || (cluster && !view.joined) || run.pending}>
          {run.pending
            ? certificate === NEW
              ? 'Certificat en cours'
              : 'En cours'
            : domain
              ? 'Enregistrer'
              : 'Créer le domaine'}
        </button>
      }
    >
      {(domain || !asked) && (
        <div className="field">
          <label htmlFor={ids[0]}>Service de destination</label>
          <select
            id={ids[0]}
            required={!domain}
            value={target}
            onChange={(e) => {
              const back = domain && e.target.value === origin
              setTarget(e.target.value)
              setTyped(back ? String(domain.port) : undefined)
              setScheme(back && domain.scheme === 'https' ? 'https' : undefined)
            }}
          >
            {domain && !origin && <option value="">{`${domain.host}, inconnu de Nexora`}</option>}
            {!domain && <option value="">Choisir un service</option>}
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
      <fieldset className="checks ways certs">
        <legend>Certificat</legend>
        {certificates.map((c) => {
          const days = daysLeft(c)
          const fit = fits(c)
          return (
            <label key={c.id} className="check">
              <input
                type="radio"
                name={ids[3]}
                disabled={days < 0 && c.id !== domain?.certificate}
                checked={certificate === c.id}
                onChange={() => setChoice(c.id)}
              />
              <span>
                {c.label || c.names.join(', ')}
                <small className="mute">
                  {c.provider === 'letsencrypt' ? 'Let’s Encrypt' : 'Ajouté dans NPM'},{' '}
                  {days < 0 ? 'expiré' : `expire dans ${plural(days, 'jour')}`}
                </small>
              </span>
              {names.length > 0 && (
                <small className={`push ${fit ? (expiresSoon(c) ? 'warn' : 'good') : 'mute'}`}>
                  {fit ? 'Couvre ce domaine' : 'Ne le couvre pas'}
                </small>
              )}
            </label>
          )
        })}
        <label className="check">
          <input type="radio" name={ids[3]} checked={certificate === NEW} onChange={() => setChoice(NEW)} />
          <span>
            Demander un nouveau certificat
            <small className="mute">Let’s Encrypt, gratuit, en une minute environ. NPM le renouvelle ensuite.</small>
          </span>
        </label>
        <label className="check">
          <input type="radio" name={ids[3]} checked={certificate === 0} onChange={() => setChoice(0)} />
          <span>
            Sans certificat
            <small className="mute">Les mots de passe et les pages circuleront en clair</small>
          </span>
          <small className="push warn">Déconseillé</small>
        </label>
      </fieldset>
      {picked && names.length > 0 && !fits(picked) && (
        <div className="failure soft">
          <b>Ce certificat ne correspond pas à {names.filter((n) => !covers(picked.names, n)).join(', ')}</b>
          <p>Les navigateurs afficheront une alerte de sécurité.</p>
        </div>
      )}
      <fieldset className="checks ways">
        <legend>Options</legend>
        {option(
          'forced',
          'Rediriger http vers https',
          certificate === 0 ? 'Demande un certificat' : 'Les visiteurs arrivent toujours sur la version chiffrée',
          certificate === 0,
        )}
        {option(
          'hsts',
          'Activer HSTS',
          'Les navigateurs refuseront http pour ce domaine pendant deux ans, même si vous revenez en arrière',
          certificate === 0 || !options.forced,
        )}
        {option('websocket', 'Accepter les WebSockets', 'Utile aux applications en temps réel')}
      </fieldset>
      {(state.lists.length > 0 || list > 0) && (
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
      {cluster && (
        <p className={view.joined ? undefined : 'note'}>
          {!view.joined
            ? 'Ce cluster Kubernetes ne tourne pas sur le même serveur que NPM, qui ne peut pas le joindre.'
            : door
              ? `${npm.shortName} joindra ${s.name} à l’adresse fixe ${door.host}:${door.port}, sans ouvrir de port à Internet. Aucun des deux n’est relancé.`
              : `${s.name} n’a pas d’adresse fixe sur ce port. Nexora lui en crée une dans Kubernetes, sans ouvrir de port à Internet.`}
        </p>
      )}
      {joining.length > 0 && (
        <>
          <p>
            {calm ? (
              <>
                {s?.name} rejoindra le réseau <b>{calm.name}</b>, où {npm.shortName} est déjà.
              </>
            ) : (
              <>
                Aucun réseau de {npm.shortName} ne convient à {s?.name}. Nexora créera le réseau <b>{fresh}</b> pour eux
                deux.
              </>
            )}
          </p>
          <Effects add={joining} remove={[]} overlap={overlap} />
        </>
      )}
      {plain}
      {run.identity}
    </Dialog>
  )
}

/** Supprime un domaine de NPM. */
export function DropDomain({ npm, name, onClose }: { npm: Service; name: string; onClose: () => void }) {
  return (
    <WithNPM npm={npm} title={`Supprimer ${name}`} onClose={onClose}>
      {(state, done) => (
        <DropForm
          npm={npm}
          name={name}
          domain={state.domains.find((d) => d.names.includes(name))}
          {...{ onClose, done }}
        />
      )}
    </WithNPM>
  )
}

function DropForm({
  npm,
  name,
  domain,
  onClose,
  done,
}: {
  npm: Service
  name: string
  domain?: Domain
  onClose: () => void
  done: () => void
}) {
  const names = domain?.names.join(', ') ?? name
  const run = useSensitive({
    action: async () => {
      if (!domain) return
      await unwrap(
        api.DELETE('/api/npm/{id}/domains/{domain}', {
          params: { path: { id: npm.id, domain: domain.id }, query: { name: names.slice(0, 300) } },
        }),
      )
    },
    onDone: done,
  })
  return (
    <Dialog
      title={`Supprimer ${name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={!domain || run.pending}>
          {run.pending ? 'En cours' : 'Supprimer le domaine'}
        </button>
      }
    >
      {domain ? (
        <p>
          {names} ne mènera plus à {domain.host}. Le service continue de tourner, et le certificat reste dans NPM.
        </p>
      ) : (
        <p>Ce domaine n’est plus dans {npm.name}.</p>
      )}
      {run.identity}
    </Dialog>
  )
}
