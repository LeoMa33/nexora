import { useId, useState } from 'react'
import { api, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { ago, dateTime, plural } from '../lib/format'
import { Dialog, Page, ServiceLogo, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { StackName, Users } from './lists'

type Secret = View['secrets'][number]
type Pending = { secret: Secret; only: 'apply' | 'replace' }

const usersOf = (view: View, secret: Secret) =>
  view.services.filter((s) => s.secrets.some((f) => f.name === secret.name))
const isDatabase = (s: Service) => /postgres|mariadb|mysql|mongo|timescale|pgvector/.test(s.image)
const own = (s: Secret) => s.stack === 'nexora' || s.name.startsWith('nexora_')

export function Secrets() {
  const view = useLive((s) => s.view)
  const [pending, setPending] = useState<Pending>()
  if (!view) return null
  return (
    <Page
      title="Secrets et fichiers"
      intro="Un secret ne peut pas être relu, même par un administrateur. Vous pouvez en revanche remplacer sa valeur."
    >
      <section>
        <h2>Secrets</h2>
        <Table
          rows={view.secrets}
          id={(x) => x.name}
          empty="Aucun secret dans ce Swarm."
          columns={[
            {
              label: 'Nom',
              width: '34%',
              cell: (x) => (
                <span>
                  <b className="mono">{x.name}</b>
                  <Warning view={view} secret={x} onApply={() => setPending({ secret: x, only: 'apply' })} />
                </span>
              ),
            },
            { label: 'Stack', cell: (x) => <StackName view={view} name={x.stack} /> },
            {
              label: 'Valeur du',
              cell: (x) => <span title={dateTime(x.updatedAt)}>{ago(x.updatedAt)}</span>,
            },
            { label: 'Utilisé par', width: '28%', cell: (x) => <Users services={usersOf(view, x)} /> },
            {
              label: 'Action',
              width: '110px',
              cell: (x) =>
                own(x) ? (
                  <span className="mute">protégé</span>
                ) : (
                  <button
                    type="button"
                    className="btn small"
                    aria-label={`Modifier ${x.name}`}
                    onClick={() => setPending({ secret: x, only: 'replace' })}
                  >
                    Modifier
                  </button>
                ),
            },
          ]}
        />
      </section>
      <section>
        <h2>Fichiers de configuration</h2>
        <Table
          rows={view.configs}
          id={(x) => x.id}
          empty="Aucun fichier de configuration dans ce Swarm."
          columns={[
            { label: 'Nom', width: '34%', cell: (x) => <b className="mono">{x.name}</b> },
            { label: 'Stack', cell: (x) => <StackName view={view} name={x.stack} /> },
            { label: 'Créé', cell: (x) => <span title={dateTime(x.createdAt)}>{ago(x.createdAt)}</span> },
            {
              label: 'Utilisé par',
              width: '34%',
              cell: (x) => <Users services={view.services.filter((s) => s.configs.some((f) => f.name === x.name))} />,
            },
          ]}
        />
      </section>
      {pending && <SecretDialog view={view} {...pending} onClose={() => setPending(undefined)} />}
    </Page>
  )
}

/** Ce qu'il reste à faire après un changement, le cas échéant. */
function Warning({ view, secret, onApply }: { view: View; secret: Secret; onApply: () => void }) {
  const late = secret.outdated.length
  if (late > 0)
    return (
      <p className="warn small">
        {plural(late, 'service')} {late > 1 ? 'lisent' : 'lit'} encore l’ancienne valeur.{' '}
        <button type="button" className="link" onClick={onApply}>
          Relancer
        </button>
      </p>
    )
  // Pendant les relances, l'ancienne valeur est gardée pour un retour en arrière.
  if (secret.reverts && !usersOf(view, secret).some((s) => s.state === 'updating' || s.state === 'starting'))
    return <p className="mute small">Redéployer la stack remettrait l’ancienne valeur.</p>
  return null
}

function SecretDialog({ view, secret, only, onClose }: Pending & { view: View; onClose: () => void }) {
  const field = useId()
  const applying = only === 'apply'
  // Figer la liste à l'ouverture : elle change pendant les relances.
  const [users] = useState(() =>
    applying ? view.services.filter((s) => secret.outdated.includes(s.id)) : usersOf(view, secret),
  )
  const [chosen, setChosen] = useState(() => users.map((s) => s.id))
  const [value, setValue] = useState('')
  const [shown, setShown] = useState(false)
  const [failed, setFailed] = useState<string[]>()

  const run = useSensitive({
    action: async () => {
      const params = { path: { id: secret.id } }
      const change = applying
        ? await unwrap(api.POST('/api/secrets/{id}/apply', { params, body: { services: chosen } }))
        : await unwrap(api.POST('/api/secrets/{id}/replace', { params, body: { value, services: chosen } }))
      setFailed(change.failed)
      if (change.failed.length === 0) onClose()
    },
    onDone: () => {},
  })
  const names = (ids: string[]) => users.filter((s) => ids.includes(s.id)).map((s) => s.name)
  const databases = applying ? [] : users.filter(isDatabase)
  const label = chosen.length > 0 ? (applying ? 'Relancer' : 'Enregistrer et relancer') : 'Enregistrer sans relancer'

  if (failed?.length)
    return (
      <Dialog title="Relance incomplète" onClose={onClose} onSubmit={onClose} actions={null} cancel="Fermer">
        <p>
          La nouvelle valeur est enregistrée, mais Swarm n’a pas pu relancer {names(failed).join(', ')}. Vous pourrez
          réessayer depuis la liste des secrets.
        </p>
      </Dialog>
    )
  return (
    <Dialog
      title={applying ? `Appliquer ${secret.name}` : `Modifier ${secret.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || (applying && chosen.length === 0)}>
          {run.pending ? 'En cours' : label}
        </button>
      }
    >
      {!applying && (
        <div className="field">
          <label htmlFor={field}>Nouvelle valeur</label>
          <textarea
            id={field}
            className={shown ? undefined : 'masked'}
            autoComplete="off"
            spellCheck={false}
            autoCapitalize="off"
            required
            value={value}
            onChange={(e) => setValue(e.target.value)}
          />
          <label className="check">
            <input type="checkbox" checked={shown} onChange={(e) => setShown(e.target.checked)} /> Afficher la valeur
          </label>
        </div>
      )}
      {users.length === 0 ? (
        <p className="mute">Aucun service n’utilise ce secret.</p>
      ) : (
        <fieldset className="checks">
          <legend>{applying ? 'Services à relancer' : 'Services qui l’utilisent, à relancer maintenant'}</legend>
          {users.map((s) => (
            <label key={s.id} className="check">
              <input
                type="checkbox"
                checked={chosen.includes(s.id)}
                onChange={(e) => setChosen((c) => (e.target.checked ? [...c, s.id] : c.filter((x) => x !== s.id)))}
              />
              <ServiceLogo service={s} size={30} /> {s.name}
            </label>
          ))}
        </fieldset>
      )}
      {users.length > 0 && (
        <p className="mute">
          Un service relancé peut être coupé quelques secondes. Un service non relancé garde l’ancienne valeur.
        </p>
      )}
      {databases.length > 0 && (
        <p className="note">
          {databases.map((s) => s.name).join(', ')} : une base de données ne lit son mot de passe qu’à sa première
          création. Changez-le aussi dans la base, sinon les autres services ne pourront plus s’y connecter.
        </p>
      )}
      {run.identity}
    </Dialog>
  )
}
