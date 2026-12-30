import { useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import { ago, dateTime } from '../lib/format'
import { everyone } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Dialog, Failure, ServiceLogo } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { RelaunchNote } from './manage'
import { Diff } from './objects'

type Config = View['configs'][number]

export const readersOf = (view: View, config: Config) =>
  everyone(view).filter((s) => s.configs.some((f) => f.name === config.name))

/** Modifie un fichier de configuration. Chaque enregistrement crée une version. */
export function ConfigDialog({ view, config, onClose }: { view: View; config: Config; onClose: () => void }) {
  const field = useId()
  const [key, setKey] = useState('')
  const [text, setText] = useState<string>()
  const [review, setReview] = useState(false)
  const paper = useQuery({
    queryKey: ['config', config.id, key],
    gcTime: 0,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: () => unwrap(api.GET('/api/configs/{id}', { params: { path: { id: config.id }, query: { key } } })),
  })
  const file = paper.data
  const value = text ?? file?.content ?? ''
  const [picked, setPicked] = useState<number>()
  if (file && review)
    return (
      <Apply
        config={config}
        users={readersOf(view, config)}
        change={{ key: file.key, content: value, base: file.version }}
        before={file.content}
        onBack={() => setReview(false)}
        onClose={onClose}
      />
    )
  return (
    <Dialog
      wide
      title={`Modifier ${config.name}`}
      onClose={onClose}
      onSubmit={() => setReview(true)}
      actions={
        <button type="submit" className="btn main" disabled={!file || value === file.content}>
          Voir l’aperçu
        </button>
      }
    >
      <Failure>{paper.isError && messageOf(paper.error)}</Failure>
      {(file?.keys.length ?? 0) > 1 && (
        <Combo
          label="Entrée"
          required
          value={key || (file?.key ?? '')}
          options={file?.keys ?? []}
          onChange={(k) => {
            if (!file?.keys.includes(k)) return
            setKey(k)
            setText(undefined)
            setPicked(undefined)
          }}
        />
      )}
      {file && (
        <div className="field">
          <label htmlFor={field}>
            {picked ? `Contenu repris de la version ${picked}` : `Contenu, version ${file.version}`}
          </label>
          <textarea
            id={field}
            className="mono paper"
            spellCheck={false}
            autoCapitalize="off"
            value={value}
            onChange={(e) => setText(e.target.value)}
          />
        </div>
      )}
      {file && file.older.length > 0 && (
        <fieldset className="checks">
          <legend>Versions précédentes</legend>
          {file.older.map((v) => (
            <p key={v.version} className="row">
              <span>
                Version {v.version}{' '}
                <span className="mute" title={dateTime(v.at)}>
                  {ago(v.at)}
                </span>
              </span>
              <button
                type="button"
                className="btn small"
                disabled={v.content === value}
                onClick={() => {
                  setText(v.content)
                  setPicked(v.version)
                }}
              >
                Reprendre ce contenu
              </button>
            </p>
          ))}
        </fieldset>
      )}
      {!config.kube && config.stack && (
        <p className="mute">
          Reportez la modification dans votre fichier de stack : la redéployer remettrait l’ancien contenu.
        </p>
      )}
    </Dialog>
  )
}

/** Relance avec la dernière version les services qui lisent encore l'ancienne. */
export const ApplyConfig = ({ view, config, onClose }: { view: View; config: Config; onClose: () => void }) => {
  const [users] = useState(() => everyone(view).filter((s) => config.outdated.includes(s.id)))
  return <Apply config={config} users={users} onClose={onClose} />
}

function Apply({
  config,
  users,
  change,
  before = '',
  onBack,
  onClose,
}: {
  config: Config
  users: Service[]
  change?: { key: string; content: string; base: number }
  before?: string
  onBack?: () => void
  onClose: () => void
}) {
  const [chosen, setChosen] = useState(() => users.map((s) => s.id))
  const [failed, setFailed] = useState<string[]>([])
  const run = useSensitive({
    action: async () => {
      const res = await unwrap(
        api.POST('/api/configs/{id}', {
          params: { path: { id: config.id } },
          body: { base: 0, ...change, services: chosen },
        }),
      )
      setFailed(res.failed)
      if (res.failed.length === 0) onClose()
    },
    onDone: () => {},
  })
  if (failed.length > 0)
    return (
      <Dialog title="Relance incomplète" onClose={onClose} onSubmit={onClose} actions={null} cancel="Fermer">
        <p>
          La version est enregistrée, mais {config.kube ? 'Kubernetes' : 'Swarm'} n’a pas pu relancer{' '}
          {users
            .filter((s) => failed.includes(s.id))
            .map((s) => s.name)
            .join(', ')}
          . Vous pourrez réessayer depuis la liste des fichiers.
        </p>
      </Dialog>
    )
  const save = change ? `Enregistrer la version ${change.base + 1}` : 'Relancer'
  return (
    <Dialog
      wide={!!change}
      title={change ? save : `Appliquer ${config.name}`}
      cancel={onBack && 'Corriger'}
      onClose={onBack ?? onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || (!change && chosen.length === 0)}>
          {run.pending ? 'En cours' : change && chosen.length > 0 ? 'Enregistrer et relancer' : save}
        </button>
      }
    >
      {change && <Diff before={before} after={change.content} />}
      {users.length === 0 ? (
        <p className="mute">Aucun service ne lit ce fichier.</p>
      ) : (
        <>
          <fieldset className="checks">
            <legend>{change ? 'Services qui le lisent, à relancer maintenant' : 'Services à relancer'}</legend>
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
          <div className="note calm">
            <RelaunchNote services={users.filter((s) => chosen.includes(s.id))} />
            {chosen.length < users.length && (
              <p>
                {config.kube
                  ? 'Un service non relancé ne lira le nouveau contenu que s’il relit son fichier de lui-même.'
                  : 'Un service non relancé garde l’ancien contenu.'}
              </p>
            )}
          </div>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
