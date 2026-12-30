import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import { addPasskey, passkeySupported } from '../api/passkey'
import { ago, dateTime, known } from '../lib/format'
import { Dialog, Failure, Field, Page, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Pending = { kind: 'passkey' } | { kind: 'password' } | { kind: 'remove'; id: string; name: string }

/** « Mozilla/5.0 (Windows NT 10.0…) Firefox/140 » devient « Firefox, Windows ». */
function device(agent: string): string {
  const pick = (list: [RegExp, string][]) => list.find(([r]) => r.test(agent))?.[1]
  const browser = pick([
    [/Edg\//, 'Edge'],
    [/OPR\//, 'Opera'],
    [/Firefox\//, 'Firefox'],
    [/Chrome\//, 'Chrome'],
    [/Safari\//, 'Safari'],
  ])
  const system = pick([
    [/Android/, 'Android'],
    [/iPhone|iPad/, 'iOS'],
    [/Windows/, 'Windows'],
    [/Mac OS/, 'macOS'],
    [/Linux/, 'Linux'],
  ])
  return [browser, system].filter(Boolean).join(', ') || 'Appareil inconnu'
}

export function Account() {
  const queries = useQueryClient()
  const account = useQuery({ queryKey: ['account'], queryFn: () => unwrap(api.GET('/api/account')) })
  const [pending, setPending] = useState<Pending>()
  const refresh = () => queries.invalidateQueries({ queryKey: ['account'] })
  const close = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/api/account/sessions/{id}', { params: { path: { id } } })),
    onSettled: refresh,
  })
  const data = account.data
  return (
    <Page title="Connexion" intro="Ce qui protège l’accès à Nexora.">
      <Failure>{account.isError && messageOf(account.error)}</Failure>
      {data && (
        <>
          <section>
            <div className="heading">
              <h2>Passkeys</h2>
              <button
                type="button"
                className="btn small"
                disabled={!passkeySupported()}
                onClick={() => setPending({ kind: 'passkey' })}
              >
                Ajouter une passkey
              </button>
            </div>
            <Table
              rows={data.passkeys}
              id={(p) => p.id}
              empty={
                passkeySupported()
                  ? 'Aucune passkey. Elle remplace le mot de passe et le code par l’empreinte, le visage ou le code de votre appareil.'
                  : 'Ce navigateur ne gère pas les passkeys à cette adresse.'
              }
              columns={[
                { label: 'Nom', cell: (p) => <b>{p.name}</b> },
                { label: 'Ajoutée', cell: (p) => dateTime(p.createdAt) },
                { label: 'Dernière utilisation', cell: (p) => (known(p.usedAt) ? ago(p.usedAt) : 'jamais') },
                {
                  label: 'Action',
                  width: '130px',
                  cell: (p) => (
                    <button
                      type="button"
                      className="btn small"
                      onClick={() => setPending({ kind: 'remove', id: p.id, name: p.name })}
                    >
                      Supprimer
                    </button>
                  ),
                },
              ]}
            />
          </section>
          <section>
            <div className="heading">
              <h2>Mot de passe et code</h2>
              <button type="button" className="btn small" onClick={() => setPending({ kind: 'password' })}>
                Changer le mot de passe
              </button>
            </div>
          </section>
          <Registries />
          <section>
            <h2>Sessions ouvertes</h2>
            <Failure>{close.isError && messageOf(close.error)}</Failure>
            <Table
              rows={data.sessions}
              id={(s) => s.id}
              empty=""
              columns={[
                { label: 'Appareil', cell: (s) => <b>{device(s.agent)}</b> },
                { label: 'Connexion par', cell: (s) => s.method },
                { label: 'Ouverte', cell: (s) => dateTime(s.createdAt) },
                { label: 'Vue', cell: (s) => ago(s.seenAt) },
                {
                  label: 'Action',
                  width: '130px',
                  cell: (s) =>
                    s.current ? (
                      <span className="mute">Cet appareil</span>
                    ) : (
                      <button type="button" className="btn small" onClick={() => close.mutate(s.id)}>
                        Fermer
                      </button>
                    ),
                },
              ]}
            />
          </section>
          <section>
            <h2>Activité</h2>
            <Table
              rows={data.journal}
              id={(j) => String(j.id)}
              empty="Aucune activité."
              columns={[
                { label: 'Date', width: '220px', cell: (j) => dateTime(j.at) },
                { label: 'Action', cell: (j) => j.action },
                {
                  label: 'Détail',
                  cell: (j) => (
                    <span className="mute">{j.detail.startsWith('Mozilla/') ? device(j.detail) : j.detail}</span>
                  ),
                },
              ]}
            />
          </section>
        </>
      )}
      {pending && (
        <Sensitive
          action={pending}
          onClose={() => setPending(undefined)}
          onDone={() => {
            setPending(undefined)
            refresh()
          }}
        />
      )}
    </Page>
  )
}

/** Une action sensible, précédée d'une vérification d'identité si la dernière est ancienne. */
function Sensitive({ action, onClose, onDone }: { action: Pending; onClose: () => void; onDone: () => void }) {
  const [value, setValue] = useState('')
  const run = useSensitive({
    action: async () => {
      if (action.kind === 'passkey') await addPasskey(value)
      else if (action.kind === 'password')
        await unwrap(api.POST('/api/account/password', { body: { password: value } }))
      else await unwrap(api.DELETE('/api/account/passkeys/{id}', { params: { path: { id: action.id } } }))
    },
    onDone,
  })
  const label = { passkey: 'Ajouter', password: 'Changer', remove: 'Supprimer' }[action.kind]
  const title = { passkey: 'Ajouter une passkey', password: 'Changer le mot de passe', remove: 'Supprimer la passkey' }[
    action.kind
  ]
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={`btn ${action.kind === 'remove' ? 'danger' : 'main'}`} disabled={run.pending}>
          {label}
        </button>
      }
    >
      {action.kind === 'passkey' && (
        <Field
          label="Nom de l’appareil"
          placeholder="PC du bureau"
          value={value}
          onChange={(e) => setValue(e.target.value)}
          autoFocus
          required
          maxLength={60}
        />
      )}
      {action.kind === 'password' && (
        <Field
          label="Nouveau mot de passe"
          type="password"
          autoComplete="new-password"
          minLength={12}
          required
          hint="12 caractères au moins. Les autres sessions seront fermées."
          value={value}
          onChange={(e) => setValue(e.target.value)}
          autoFocus
        />
      )}
      {action.kind === 'remove' && <p>« {action.name} » ne permettra plus de se connecter.</p>}
      {run.identity}
    </Dialog>
  )
}

/** Les accès aux registres d'où Docker télécharge des images privées. */
function Registries() {
  const list = useQuery({ queryKey: ['registries'], queryFn: () => unwrap(api.GET('/api/registries')) })
  const [open, setOpen] = useState<{ host: string; drop?: boolean }>()
  return (
    <section>
      <div className="heading">
        <h2>Registres d’images privés</h2>
        <button type="button" className="btn small" onClick={() => setOpen({ host: '' })}>
          Ajouter un registre
        </button>
      </div>
      <Table
        rows={list.data ?? []}
        id={(r) => r.host}
        empty="Aucun. Les images publiques n’en ont pas besoin."
        columns={[
          { label: 'Adresse', cell: (r) => <b className="mono">{r.host}</b> },
          { label: 'Identifiant', cell: (r) => r.username },
          { label: 'Ajouté', cell: (r) => dateTime(r.createdAt) },
          {
            label: 'Actions',
            width: '200px',
            cell: (r) => (
              <span className="acts">
                <button type="button" className="btn small" onClick={() => setOpen({ host: r.host })}>
                  Modifier
                </button>
                <button type="button" className="btn small alert" onClick={() => setOpen({ host: r.host, drop: true })}>
                  Oublier
                </button>
              </span>
            ),
          },
        ]}
      />
      {open && (
        <RegistryDialog
          {...open}
          onClose={() => setOpen(undefined)}
          onDone={() => {
            setOpen(undefined)
            list.refetch()
          }}
        />
      )}
    </section>
  )
}

function RegistryDialog({
  host: known,
  drop,
  onClose,
  onDone,
}: {
  host: string
  drop?: boolean
  onClose: () => void
  onDone: () => void
}) {
  const [host, setHost] = useState(known)
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const run = useSensitive({
    action: () =>
      drop
        ? unwrap(api.DELETE('/api/registries/{host}', { params: { path: { host } } }))
        : unwrap(api.POST('/api/registries', { body: { host, username, password } })),
    onDone,
  })
  return (
    <Dialog
      title={drop ? `Oublier ${known}` : known ? `Modifier ${known}` : 'Ajouter un registre'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={drop ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {drop ? 'Oublier le registre' : 'Enregistrer'}
        </button>
      }
    >
      {drop ? (
        <p>
          Les services déjà lancés continuent. Nexora ne pourra plus installer d’image privée venant de ce registre.
        </p>
      ) : (
        <>
          <Field
            label="Adresse"
            required
            readOnly={!!known}
            placeholder="ghcr.io"
            value={host}
            onChange={(e) => setHost(e.target.value)}
            hint="docker.io pour Docker Hub"
          />
          <Field
            label="Identifiant"
            required
            autoComplete="off"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
          />
          <Field
            label="Mot de passe ou jeton"
            type="password"
            autoComplete="new-password"
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            hint="Un jeton limité à la lecture suffit. Nexora le garde chiffré."
          />
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
