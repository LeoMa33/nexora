import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { ApiError, api, messageOf, unwrap } from '../api/client'
import { addPasskey, passkeySupported } from '../api/passkey'
import { ago, dateTime, known } from '../lib/format'
import { Dialog, Failure, Field, Page, Table } from '../ui/parts'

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
  const [identity, setIdentity] = useState(false)
  const [value, setValue] = useState('')
  const [password, setPassword] = useState('')
  const [digits, setDigits] = useState('')
  const run = useMutation({
    mutationFn: async () => {
      if (identity) {
        await unwrap(api.POST('/api/account/confirm', { body: { password, digits } }))
        setIdentity(false)
      }
      if (action.kind === 'passkey') await addPasskey(value)
      else if (action.kind === 'password')
        await unwrap(api.POST('/api/account/password', { body: { password: value } }))
      else await unwrap(api.DELETE('/api/account/passkeys/{id}', { params: { path: { id: action.id } } }))
    },
    onSuccess: onDone,
    onError: (e) => {
      if (e instanceof ApiError && e.status === 403) setIdentity(true)
    },
  })
  const label = { passkey: 'Ajouter', password: 'Changer', remove: 'Supprimer' }[action.kind]
  const title = { passkey: 'Ajouter une passkey', password: 'Changer le mot de passe', remove: 'Supprimer la passkey' }[
    action.kind
  ]
  const asked = run.error instanceof ApiError && run.error.status === 403
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={() => run.mutate()}
      actions={
        <button
          type="submit"
          className={`btn ${action.kind === 'remove' ? 'danger' : 'main'}`}
          disabled={run.isPending}
        >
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
      {identity && (
        <>
          <p>Votre dernière vérification date de plus de 10 minutes. Confirmez votre identité pour continuer.</p>
          <Field
            label="Mot de passe actuel"
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          <Field
            label="Code à 6 chiffres"
            inputMode="numeric"
            autoComplete="one-time-code"
            required
            value={digits}
            onChange={(e) => setDigits(e.target.value)}
          />
        </>
      )}
      <Failure>{run.isError && !asked && messageOf(run.error)}</Failure>
    </Dialog>
  )
}
