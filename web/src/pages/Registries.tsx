import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import type { components } from '../api/schema'
import { ago, bytes, known, plural } from '../lib/format'
import { Dialog, Failure, Field, Page, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Deploys } from './deploys'
import { Flaws } from './flaws'
import { OwnRegistries } from './sweep'

type Entry = components['schemas']['Entry']
type Repo = components['schemas']['ShelfRepo']
type Version = components['schemas']['ShelfVersion']

const NAMES: Record<string, string> = { 'ghcr.io': 'GitHub', 'docker.io': 'Docker Hub' }

const tokenHint = (host: string) =>
  /ghcr\.io/.test(host)
    ? 'Un jeton « classic » de GitHub avec read:packages. Ajoutez delete:packages pour faire le ménage d’ici.'
    : 'Un jeton limité à la lecture suffit. Nexora le garde chiffré.'

export function Registries() {
  const list = useQuery({ queryKey: ['registries'], queryFn: () => unwrap(api.GET('/api/registries')) })
  const queries = useQueryClient()
  const [open, setOpen] = useState<{ host: string; drop?: boolean }>()
  return (
    <Page
      title="Registres"
      intro="D’où viennent vos images. Seules les images privées ont besoin d’un registre enregistré."
      aside={
        <button type="button" className="btn main" onClick={() => setOpen({ host: '' })}>
          Ajouter un registre
        </button>
      }
    >
      <Failure>{list.isError && messageOf(list.error)}</Failure>
      {list.data?.length === 0 && <p className="empty">Aucun registre enregistré.</p>}
      {list.data?.map((r) => (
        <Shelf key={r.host} entry={r} onOpen={(drop) => setOpen({ host: r.host, drop })} />
      ))}
      <Deploys />
      <OwnRegistries />
      <Flaws />
      {open && (
        <RegistryDialog
          {...open}
          onClose={() => setOpen(undefined)}
          onDone={() => {
            setOpen(undefined)
            list.refetch()
            queries.resetQueries({ queryKey: ['shelf'] })
          }}
        />
      )}
    </Page>
  )
}

function Shelf({ entry: r, onOpen }: { entry: Entry; onOpen: (drop: boolean) => void }) {
  const [repo, setRepo] = useState<Repo>()
  const state = useQuery({
    queryKey: ['shelf', r.host, r.username, r.createdAt],
    staleTime: 60_000,
    queryFn: () => unwrap(api.GET('/api/registries/{host}/images', { params: { path: { host: r.host } } })),
  })
  return (
    <section>
      <div className="heading">
        <h2>
          {NAMES[r.host] ?? r.host} {state.isSuccess && <span className="state good">connecté</span>}
          {state.isError && <span className="state bad">ne répond pas comme prévu</span>}
        </h2>
        <span className="acts">
          <button type="button" className="btn small" disabled={state.isFetching} onClick={() => state.refetch()}>
            {state.isFetching ? 'Essai en cours' : 'Essayer la connexion'}
          </button>
          <button type="button" className="btn small" onClick={() => onOpen(false)}>
            Modifier
          </button>
          <button type="button" className="btn small alert" onClick={() => onOpen(true)}>
            Oublier
          </button>
        </span>
      </div>
      <p className="mute">
        <span className="mono">{r.host}</span>, compte {r.username}
        {state.data && state.data.rights.length > 0 && `, droits : ${state.data.rights.join(', ')}`}
      </p>
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {state.data?.notes.map((n) => (
        <p key={n} className="mute">
          {n}
        </p>
      ))}
      {state.isPending && <p className="mute">Lecture des images.</p>}
      {state.data && (
        <Table
          rows={state.data.repos}
          id={(x) => x.path}
          empty="Aucune image dans ce registre."
          columns={[
            {
              label: 'Image',
              cell: (x) => (
                <span>
                  <b className="mono">{x.path}</b>
                  {x.empty && <small className="mute">vide, plus aucune version</small>}
                </span>
              ),
            },
            {
              label: 'Utilisée par',
              cell: (x) => x.services.join(', ') || <span className="mute">aucun service</span>,
            },
            {
              label: 'Publiée',
              cell: (x) => (known(x.updated) ? ago(x.updated) : <span className="mute">inconnu</span>),
            },
            {
              label: 'Actions',
              width: '150px',
              cell: (x) => (
                <button type="button" className="btn small" onClick={() => setRepo(x)}>
                  Voir les versions
                </button>
              ),
            },
          ]}
        />
      )}
      {repo && <Versions host={r.host} path={repo.path} onClose={() => setRepo(undefined)} />}
    </section>
  )
}

const label = (v: Version) => v.tags.join(', ') || `sans étiquette, ${v.digest.slice(7, 19)}`

function Versions({ host, path, onClose }: { host: string; path: string; onClose: () => void }) {
  const [picked, setPicked] = useState(new Set<string>())
  const [keep, setKeep] = useState('5')
  const state = useQuery({
    queryKey: ['shelf-versions', host, path],
    gcTime: 0,
    refetchOnMount: 'always',
    queryFn: () => unwrap(api.GET('/api/registries/{host}/versions', { params: { path: { host }, query: { path } } })),
  })
  const [done, setDone] = useState<components['schemas']['Cleaned']>()
  const run = useSensitive({
    action: () =>
      unwrap(api.POST('/api/registries/clean', { body: { host, path, ids: [...picked] } })).then((r) => {
        setDone(r)
        setPicked(new Set())
        state.refetch()
      }),
    onDone: () => {},
  })
  const list = state.data?.versions ?? []
  const free = list.filter((v) => v.services.length === 0)
  const chosen = list.filter((v) => picked.has(v.id))
  // Les plus récentes d'abord : garder les N premières, et ce qui sert ou a servi.
  const older = () =>
    setPicked(
      new Set(list.filter((v, i) => i >= Number(keep) && free.includes(v) && !v.former.length).map((v) => v.id)),
    )
  const can = state.data?.canDelete
  return (
    <Dialog
      title={path}
      onClose={onClose}
      onSubmit={run.submit}
      cancel="Fermer"
      actions={
        can && (
          <button type="submit" className="btn danger" disabled={run.pending || picked.size === 0}>
            {run.pending ? 'Suppression' : picked.size ? `Supprimer ${plural(picked.size, 'version')}` : 'Supprimer'}
          </button>
        )
      }
    >
      {done && (
        <p className="good">
          {done.freed ? `${bytes(done.freed)} supprimés du registre au plus.` : 'Rien n’a été supprimé.'}
        </p>
      )}
      {done && done.failed.length > 0 && <Failure>Non supprimé : {done.failed.join(' ; ')}</Failure>}
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {state.isPending && <p>Lecture des versions et de leur taille.</p>}
      {state.data?.note && (
        <p className="mute">
          {state.data.note}{' '}
          {state.data.link && (
            <a href={state.data.link} target="_blank" rel="noreferrer">
              Ouvrir la page de l’image
            </a>
          )}
        </p>
      )}
      {can && free.length > 0 && (
        <div className="line two end">
          <Field
            label="Versions récentes à garder"
            type="number"
            min={0}
            max={400}
            value={keep}
            onChange={(e) => setKeep(e.target.value)}
          />
          <button type="button" className="btn" onClick={older}>
            Cocher les plus anciennes
          </button>
        </div>
      )}
      {list.length > 0 && (
        <fieldset className="checks ways">
          <legend>
            {plural(list.length, 'version')}
            {state.data?.partial && ', le registre en a d’autres'}
          </legend>
          {list.map((v) => {
            const used = v.services.length > 0
            const text = (
              <span>
                <span className="mono">{label(v)}</span>
                <small className="mute">
                  {[known(v.created) && ago(v.created), v.size > 0 && bytes(v.size), v.platforms.join(' et ')]
                    .filter(Boolean)
                    .join(', ')}
                </small>
                {used && <small className="good">Utilisée par {v.services.join(', ')}</small>}
                {v.former.length > 0 && (
                  <small className="warn">{v.former.join(', ')} ne pourra plus y revenir si vous la supprimez</small>
                )}
              </span>
            )
            return can ? (
              <label key={v.id} className="check">
                <input
                  type="checkbox"
                  disabled={used}
                  checked={picked.has(v.id)}
                  onChange={() =>
                    setPicked((p) => {
                      const next = new Set(p)
                      if (!next.delete(v.id)) next.add(v.id)
                      return next
                    })
                  }
                />
                {text}
              </label>
            ) : (
              <div key={v.id} className="check">
                {text}
              </div>
            )
          })}
        </fieldset>
      )}
      {chosen.length > 0 && (
        <p>
          La suppression est définitive. Jusqu’à <b>{bytes(chosen.reduce((n, v) => n + v.size, 0))}</b> seront libérés
          dans le registre.
        </p>
      )}
      {run.identity}
    </Dialog>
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
            hint={tokenHint(host)}
          />
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
