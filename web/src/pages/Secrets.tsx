import { useId, useState } from 'react'
import { api, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { ago, dateTime, plural } from '../lib/format'
import { everyone, isDatabase, isKube, isOwn, spaceOf } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Dialog, Field, Page, ServiceLogo, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { ApplyConfig, ConfigDialog, readersOf } from './configs'
import { StackName, Users } from './lists'
import { RelaunchNote } from './manage'

type Secret = View['secrets'][number]
type Pending = { secret: Secret; only: 'apply' | 'replace' }

const usersOf = (view: View, secret: Secret) =>
  everyone(view).filter((s) => s.secrets.some((f) => f.name === secret.name))

export function Secrets() {
  const view = useLive((s) => s.view)
  const [pending, setPending] = useState<Pending>()
  const [creating, setCreating] = useState(false)
  const [file, setFile] = useState<{ config: View['configs'][number]; apply?: boolean }>()
  if (!view) return null
  return (
    <Page
      title="Secrets et fichiers"
      intro="Un secret ne peut pas être relu, même par un administrateur. Vous pouvez en revanche remplacer sa valeur."
      aside={
        <button type="button" className="btn main" onClick={() => setCreating(true)}>
          Créer un secret
        </button>
      }
    >
      <section>
        <h2>Secrets</h2>
        <Table
          rows={view.secrets}
          id={(x) => x.id}
          empty="Aucun secret."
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
                isOwn(x) ? (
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
          empty="Aucun fichier de configuration."
          columns={[
            {
              label: 'Nom',
              width: '34%',
              cell: (x) => (
                <span>
                  <b className="mono">{x.name}</b>
                  {x.outdated.length > 0 ? (
                    <p className="warn small">
                      {plural(x.outdated.length, 'service')} {x.outdated.length > 1 ? 'lisent' : 'lit'} encore
                      l’ancienne version.{' '}
                      <button type="button" className="link" onClick={() => setFile({ config: x, apply: true })}>
                        Relancer
                      </button>
                    </p>
                  ) : (
                    x.reverts && <p className="mute small">Redéployer la stack remettrait l’ancien contenu.</p>
                  )}
                </span>
              ),
            },
            { label: 'Stack', cell: (x) => <StackName view={view} name={x.stack} /> },
            { label: 'Version', width: '80px', cell: (x) => x.version ?? 1 },
            { label: 'Du', cell: (x) => <span title={dateTime(x.updatedAt)}>{ago(x.updatedAt)}</span> },
            {
              label: 'Utilisé par',
              width: '28%',
              cell: (x) => <Users services={readersOf(view, x)} />,
            },
            {
              label: 'Action',
              width: '110px',
              cell: (x) =>
                isOwn(x) ? (
                  <span className="mute">protégé</span>
                ) : (
                  <button
                    type="button"
                    className="btn small"
                    aria-label={`Modifier ${x.name}`}
                    onClick={() => setFile({ config: x })}
                  >
                    Modifier
                  </button>
                ),
            },
          ]}
        />
      </section>
      {pending && <SecretDialog view={view} {...pending} onClose={() => setPending(undefined)} />}
      {file &&
        (file.apply ? (
          <ApplyConfig view={view} config={file.config} onClose={() => setFile(undefined)} />
        ) : (
          <ConfigDialog view={view} config={file.config} onClose={() => setFile(undefined)} />
        ))}
      {creating && <CreateSecret view={view} onClose={() => setCreating(false)} />}
    </Page>
  )
}

function CreateSecret({ view, onClose }: { view: View; onClose: () => void }) {
  const field = useId()
  const [name, setName] = useState('')
  const [value, setValue] = useState('')
  const linked = view.orchestrators.some((o) => o.kind === 'kubernetes')
  const [kube, setKube] = useState(linked)
  const [stack, setStack] = useState('')
  const [key, setKey] = useState('valeur')
  const run = useSensitive({
    action: () =>
      unwrap(api.POST('/api/secrets', { body: { name, value, kube, ...(kube ? { stack, key } : { stack: '' }) } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Créer un secret"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Créer le secret'}
        </button>
      }
    >
      {linked && (
        <fieldset className="checks ways">
          <legend>Pour quels services</legend>
          <label className="check">
            <input type="radio" name="ou" checked={kube} onChange={() => setKube(true)} /> Kubernetes
          </label>
          <label className="check">
            <input type="radio" name="ou" checked={!kube} onChange={() => setKube(false)} /> Docker Swarm
          </label>
        </fieldset>
      )}
      {kube && (
        <Combo
          label="Espace de noms"
          placeholder="default"
          hint="Seuls les services de cet espace pourront le lire"
          value={stack}
          options={[...new Set(view.services.filter(isKube).map(spaceOf))].sort()}
          onChange={setStack}
        />
      )}
      <Field
        label="Nom"
        required
        maxLength={64}
        autoComplete="off"
        pattern={kube ? '[a-z0-9]([a-z0-9.\\-]*[a-z0-9])?' : '[a-zA-Z0-9]([a-zA-Z0-9._\\-]*[a-zA-Z0-9])?'}
        title={kube ? 'Minuscules, chiffres, tirets et points' : 'Lettres sans accent, chiffres, tirets et points'}
        value={name}
        onChange={(e) => setName(e.target.value)}
      />
      {kube && (
        <Field
          label="Entrée"
          required
          maxLength={253}
          pattern="[a-zA-Z0-9._\-]+"
          title="Lettres sans accent, chiffres, tirets et points"
          hint="Un secret de Kubernetes peut en contenir plusieurs"
          value={key}
          onChange={(e) => setKey(e.target.value)}
        />
      )}
      <div className="field">
        <label htmlFor={field}>Valeur</label>
        <textarea
          id={field}
          className="masked"
          autoComplete="off"
          spellCheck={false}
          required
          value={value}
          onChange={(e) => setValue(e.target.value)}
        />
      </div>
      <p className="mute">Gardez-en une copie si vous en avez besoin ailleurs : personne ne pourra la relire ici.</p>
      {run.identity}
    </Dialog>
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
    applying
      ? everyone(view).filter((s) => secret.outdated.includes(s.id))
      : // Kubernetes donne la nouvelle valeur au prochain passage d'une tâche.
        usersOf(view, secret).filter((s) => !(s.task && isKube(s))),
  )
  const [chosen, setChosen] = useState(() => users.map((s) => s.id))
  const [value, setValue] = useState('')
  const [shown, setShown] = useState(false)
  const keys = secret.keys ?? []
  const [key, setKey] = useState(keys[0] ?? '')
  const [failed, setFailed] = useState<string[]>()

  const run = useSensitive({
    action: async () => {
      const params = { path: { id: secret.id } }
      const change = applying
        ? await unwrap(api.POST('/api/secrets/{id}/apply', { params, body: { services: chosen } }))
        : await unwrap(
            api.POST('/api/secrets/{id}/replace', {
              params,
              body: { value, key: secret.kube ? key : undefined, services: chosen },
            }),
          )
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
          La nouvelle valeur est enregistrée, mais {secret.kube ? 'Kubernetes' : 'Swarm'} n’a pas pu relancer{' '}
          {names(failed).join(', ')}. Vous pourrez réessayer depuis la liste des secrets.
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
      {!applying && secret.kube && (
        <Combo
          label="Entrée"
          required
          value={key}
          options={keys}
          hint={key && !keys.includes(key) ? 'Nouvelle entrée, ajoutée au secret' : undefined}
          onChange={setKey}
        />
      )}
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
        <div className="note calm">
          <RelaunchNote services={users.filter((s) => chosen.includes(s.id))} />
          {chosen.length < users.length && <p>Un service non relancé garde l’ancienne valeur.</p>}
        </div>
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
