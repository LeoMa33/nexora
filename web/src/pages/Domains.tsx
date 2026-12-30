import { useMutation } from '@tanstack/react-query'
import { getRouteApi, Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { dateTime, plural } from '../lib/format'
import { keepersOf } from '../lib/moves'
import { Dialog, Failure, Page, ServiceLogo, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import {
  type Certificate,
  type Domain,
  DropDomain,
  daysLeft,
  expiresSoon,
  PublishDialog,
  targetOf,
  useConnect,
  useNPM,
} from './publish'

const route = getRouteApi('/app/domaines')

/** Les domaines de Nginx Proxy Manager, et de quoi en ajouter. */
export function Domains() {
  const view = useLive((s) => s.view)
  const { service } = route.useSearch()
  const [picked, pick] = useState('')
  if (!view) return null
  const list = keepersOf(view)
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
  const go = route.useNavigate()
  const [adding, setAdding] = useState(false)
  const [dropping, setDropping] = useState<Domain>()
  const [editing, setEditing] = useState<Domain>()
  const [switching, setSwitching] = useState<Domain>()
  const { state, refresh } = useNPM(npm)
  const leave = useMutation({
    mutationFn: () => unwrap(api.DELETE('/api/npm/{id}/login', { params: { path: { id: npm.id } } })),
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
            width: '290px',
            cell: (d) => (
              <span className="acts">
                <button
                  type="button"
                  className="btn small"
                  aria-label={`Modifier ${d.names[0]}`}
                  onClick={() => setEditing(d)}
                >
                  Modifier
                </button>
                <button
                  type="button"
                  className="btn small"
                  aria-label={`${d.enabled ? 'Désactiver' : 'Activer'} ${d.names[0]}`}
                  onClick={() => setSwitching(d)}
                >
                  {d.enabled ? 'Désactiver' : 'Activer'}
                </button>
                <button
                  type="button"
                  className="btn small alert"
                  aria-label={`Supprimer ${d.names[0]}`}
                  onClick={() => setDropping(d)}
                >
                  Supprimer
                </button>
              </span>
            ),
          },
        ]}
      />
      {data.streams.length > 0 && (
        <section>
          <h2>Flux</h2>
          <p className="mute">
            Des ports que NPM transmet tels quels, sans domaine ni certificat. Ils se règlent dans NPM, onglet Streams.
          </p>
          <Table
            rows={data.streams}
            id={(x) => String(x.id)}
            empty=""
            columns={[
              {
                label: 'Port ouvert',
                width: '32%',
                cell: (x) => (
                  <>
                    <b>{x.port}</b>{' '}
                    <span className="mute">{[x.tcp && 'TCP', x.udp && 'UDP'].filter(Boolean).join(', ')}</span>
                  </>
                ),
              },
              {
                label: 'Envoyé vers',
                cell: (x) => {
                  const s = view.services.find((y) => y.id === x.service)
                  return s ? (
                    <span className="cell">
                      <ServiceLogo service={s} size={30} />
                      <Link to="/" search={{ service: s.id }}>
                        {s.name}
                      </Link>
                      <span className="mute">port {x.target}</span>
                    </span>
                  ) : (
                    <span className="mono">
                      {x.host}:{x.target}
                    </span>
                  )
                },
              },
              {
                label: 'État',
                width: '20%',
                cell: (x) => (
                  <span className={x.enabled ? 'state good' : 'state idle'}>
                    {x.enabled ? 'En service' : 'Désactivé'}
                  </span>
                ),
              },
            ]}
          />
        </section>
      )}
      <section>
        <h2>Certificats</h2>
        <Table
          rows={data.certificates}
          id={(c) => String(c.id)}
          empty="Aucun certificat dans NPM."
          columns={[
            { label: 'Certificat', width: '34%', cell: (c) => <b>{c.label || c.names.join(', ')}</b> },
            { label: 'Origine', cell: (c) => (c.provider === 'letsencrypt' ? 'Let’s Encrypt' : 'Ajouté dans NPM') },
            {
              label: 'Domaines servis',
              cell: (c) => {
                const used = data.domains.filter((d) => d.certificate === c.id).flatMap((d) => d.names)
                return used.join(', ') || <span className="mute">aucun</span>
              },
            },
            {
              label: 'Expiration',
              cell: (c) => (
                <span title={dateTime(c.expires)}>
                  <Expiry certificate={c} />
                </span>
              ),
            },
          ]}
        />
      </section>
      {(adding || target) && <PublishDialog key={target?.id} view={view} npm={npm} service={target} onClose={close} />}
      {editing?.names[0] && (
        <PublishDialog view={view} npm={npm} name={editing.names[0]} onClose={() => setEditing(undefined)} />
      )}
      {switching && (
        <SwitchDialog
          npm={npm}
          domain={switching}
          onClose={() => setSwitching(undefined)}
          onDone={() => {
            refresh()
            setSwitching(undefined)
          }}
        />
      )}
      {dropping?.names[0] && <DropDomain npm={npm} name={dropping.names[0]} onClose={() => setDropping(undefined)} />}
    </Page>
  )
}

function Target({ view, npm, domain }: { view: View; npm: Service; domain: Domain }) {
  const s = view.services.find((x) => x.id === targetOf(view, npm, domain))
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
  return (
    <span>
      <Expiry certificate={c} />
      <small className="mute">{c.provider === 'letsencrypt' ? 'Let’s Encrypt' : c.label}</small>
    </span>
  )
}

function Expiry({ certificate: c }: { certificate: Certificate }) {
  const days = daysLeft(c)
  return (
    <span className={`state ${days < 0 ? 'bad' : expiresSoon(c) ? 'warn' : 'good'}`}>
      {days < 0 ? 'Expiré' : `Valable ${plural(days, 'jour')}`}
    </span>
  )
}

function Connect({ npm, onDone }: { npm: Service; onDone: () => void }) {
  const run = useConnect(npm, onDone)
  return (
    <form
      className="import narrow"
      onSubmit={(e) => {
        e.preventDefault()
        run.submit()
      }}
    >
      <section className="block">{run.fields}</section>
      {run.identity}
      <button type="submit" className="btn main" disabled={run.pending}>
        {run.pending ? 'Connexion' : 'Connecter'}
      </button>
    </form>
  )
}

function SwitchDialog({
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
        api.POST('/api/npm/{id}/domains/{domain}/switch', {
          params: { path: { id: npm.id, domain: domain.id } },
          body: { name: name.slice(0, 300), enabled: !domain.enabled },
        }),
      ),
    onDone,
  })
  return (
    <Dialog
      title={`${domain.enabled ? 'Désactiver' : 'Activer'} ${domain.names[0]}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : domain.enabled ? 'Désactiver le domaine' : 'Activer le domaine'}
        </button>
      }
    >
      <p>
        {domain.enabled
          ? `${name} ne répondra plus aux visiteurs. Ses réglages restent dans NPM pour le réactiver.`
          : `${name} répondra de nouveau aux visiteurs, avec les mêmes réglages.`}
      </p>
      {run.identity}
    </Dialog>
  )
}
