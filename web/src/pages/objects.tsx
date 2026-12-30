import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { api, messageOf, type Schemas, unwrap } from '../api/client'
import { type Kind, kindLabel, sortKinds } from '../lib/desk'
import { diffLines } from '../lib/diff'
import { ago, plural } from '../lib/format'
import { Dialog, Failure, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Thing = Schemas['KubeThing']
type Review = Schemas['KubeReview']
type Edit = Schemas['KubeEdit']

const EMPTY =
  'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: exemple\n  namespace: default\ndata:\n  cle: valeur\n'
const queryOf = (k: Kind, space = '') => ({ group: k.group, version: k.version, resource: k.resource, space })

/** Tous les objets du cluster, avec leur définition. */
export function Objects({ spaces, wanted = '' }: { spaces: string[]; wanted?: string }) {
  // « groupe/type/espace/nom » ouvre directement cet objet.
  const [group, resource, at = '', named] = wanted.split('/')
  const kinds = useQuery({ queryKey: ['desk-kinds'], queryFn: () => unwrap(api.GET('/api/desk/kinds')) })
  const all = sortKinds(kinds.data ?? [])
  const [chosen, setChosen] = useState(resource ? `${group}/${resource}` : '')
  const [space, setSpace] = useState(at)
  const [search, setSearch] = useState('')
  const [open, setOpen] = useState<{ thing?: Pick<Thing, 'name' | 'space'> } | undefined>(
    named ? { thing: { name: named, space: at } } : undefined,
  )
  const [drop, setDrop] = useState<Thing>()
  const id = useId()
  const key = (k: Kind) => `${k.group}/${k.resource}`
  const kind = all.find((k) => key(k) === chosen) ?? all[0]
  const list = useQuery({
    queryKey: ['desk-list', kind && key(kind), space],
    enabled: Boolean(kind),
    refetchInterval: 10_000,
    queryFn: () =>
      unwrap(api.GET('/api/desk/objects', { params: { query: queryOf(kind as Kind, kind?.spaced ? space : '') } })),
  })
  if (open)
    return (
      <Sheet
        kind={kind}
        thing={open.thing}
        onClose={() => {
          setOpen(undefined)
          list.refetch()
        }}
      />
    )
  const rows = (list.data ?? []).filter((x) => x.name.includes(search.trim().toLowerCase()))
  return (
    <section>
      <div className="heading">
        <h2>Objets</h2>
        <button type="button" className="btn small" onClick={() => setOpen({})}>
          Écrire une définition
        </button>
      </div>
      <p className="mute">
        Pour ce que Nexora ne règle pas ailleurs. Les secrets et mots de passe restent masqués, vous verrez chaque
        changement avant de l’appliquer.
      </p>
      <Failure>{kinds.isError && messageOf(kinds.error)}</Failure>
      <div className="couple">
        <select
          id={id}
          aria-label="Type d’objet"
          value={kind ? key(kind) : ''}
          onChange={(e) => setChosen(e.target.value)}
        >
          {all.map((k) => (
            <option key={key(k)} value={key(k)}>
              {kindLabel(k, all)}
            </option>
          ))}
        </select>
        {kind?.spaced && (
          <select aria-label="Espace de noms" value={space} onChange={(e) => setSpace(e.target.value)}>
            <option value="">Tous les espaces</option>
            {spaces.map((s) => (
              <option key={s}>{s}</option>
            ))}
          </select>
        )}
        <input
          type="search"
          aria-label="Chercher un objet"
          placeholder="Chercher un objet"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
      </div>
      <Failure>{list.isError && messageOf(list.error)}</Failure>
      {list.data && (
        <Table
          rows={rows}
          id={(x) => `${x.space}/${x.name}`}
          empty="Aucun objet de ce type."
          columns={[
            {
              label: 'Nom',
              cell: (x) => (
                <span>
                  <b className="mono">{x.name}</b>
                  {x.owner && <small className="mute">tenu par {x.owner}</small>}
                </span>
              ),
            },
            { label: 'Espace', width: '180px', cell: (x) => x.space || <span className="mute">tout le cluster</span> },
            { label: 'Créé', width: '150px', cell: (x) => ago(x.createdAt) },
            {
              label: 'Actions',
              width: '210px',
              cell: (x) => (
                <span className="acts">
                  <button type="button" className="btn small" onClick={() => setOpen({ thing: x })}>
                    Définition
                  </button>
                  <button type="button" className="btn small alert" onClick={() => setDrop(x)}>
                    Supprimer
                  </button>
                </span>
              ),
            },
          ]}
        />
      )}
      {drop && kind && (
        <DropDialog
          kind={kind}
          thing={drop}
          onClose={() => {
            setDrop(undefined)
            list.refetch()
          }}
        />
      )}
    </section>
  )
}

const LOSES: Record<string, string> = {
  Namespace: 'Tout ce que contient cet espace disparaît avec lui : services, volumes, données et secrets.',
  PersistentVolumeClaim: 'Les données de ce volume seront perdues.',
  PersistentVolume: 'Les données de ce volume peuvent être perdues.',
  Secret: 'Les services qui le lisent ne redémarreront plus sans lui.',
  ConfigMap: 'Les services qui le lisent ne redémarreront plus sans lui.',
  CustomResourceDefinition: 'Tous les objets de ce type disparaissent avec lui, dans tout le cluster.',
}

function DropDialog({ kind, thing: x, onClose }: { kind: Kind; thing: Thing; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const id = useId()
  const run = useSensitive({
    action: () =>
      unwrap(
        api.DELETE('/api/desk/objects/{name}', { params: { path: { name: x.name }, query: queryOf(kind, x.space) } }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Supprimer ${x.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn alert" disabled={run.pending || typed !== x.name}>
          Supprimer définitivement
        </button>
      }
    >
      <p>
        {kind.kind} de {x.space || 'tout le cluster'}. {LOSES[kind.kind] ?? 'Ce qu’il a créé disparaît avec lui.'}
      </p>
      {x.owner && <p className="note">{x.owner} le recréera sans doute aussitôt.</p>}
      <div className="field">
        <label htmlFor={id}>Écrivez {x.name} pour confirmer</label>
        <input id={id} value={typed} autoComplete="off" onChange={(e) => setTyped(e.target.value)} />
      </div>
      {run.identity}
    </Dialog>
  )
}

/** Une définition, modifiée ici puis vérifiée par Kubernetes avant d'être appliquée. */
function Sheet({ kind, thing, onClose }: { kind?: Kind; thing?: Pick<Thing, 'name' | 'space'>; onClose: () => void }) {
  const id = useId()
  const [text, setText] = useState<string>()
  const paper = useQuery({
    queryKey: ['desk-paper', kind?.group, kind?.resource, thing?.space, thing?.name],
    enabled: Boolean(kind && thing),
    gcTime: 0,
    queryFn: () =>
      unwrap(
        api.GET('/api/desk/objects/{name}', {
          params: { path: { name: thing?.name ?? '' }, query: queryOf(kind as Kind, thing?.space) },
        }),
      ),
  })
  const value = text ?? paper.data?.text ?? ''
  const review = useMutation({
    mutationFn: (t: string) => unwrap(api.POST('/api/desk/review', { body: { text: t } })),
  })
  return (
    <section>
      <div className="heading">
        <h2>{thing ? thing.name : 'Nouvelle définition'}</h2>
        <button type="button" className="btn small" onClick={onClose}>
          Revenir à la liste
        </button>
      </div>
      {!thing && <p className="mute">Collez un fichier YAML pour Kubernetes. Il peut contenir plusieurs objets.</p>}
      {thing && paper.isPending && <p className="mute">Lecture de la définition.</p>}
      <Failure>{paper.isError && messageOf(paper.error)}</Failure>
      {paper.data?.owner && (
        <p className="note">
          Cet objet est tenu par {paper.data.owner}. Vos changements risquent d’être effacés à sa prochaine mise à jour.
        </p>
      )}
      {(paper.data?.hidden ?? 0) > 0 && (
        <p className="note calm">
          {plural(paper.data?.hidden ?? 0, 'valeur masquée', 'valeurs masquées')}. Laissez « masqué par Nexora » pour la
          garder, ou écrivez une nouvelle valeur à la place.
        </p>
      )}
      {(!thing || paper.data) && (
        <form
          className="sheet"
          onSubmit={(e) => {
            e.preventDefault()
            review.mutate(value)
          }}
        >
          <div className="field">
            <label htmlFor={id}>Définition</label>
            <textarea
              id={id}
              className="mono paper tall"
              spellCheck={false}
              required
              placeholder={EMPTY}
              value={value}
              onChange={(e) => {
                setText(e.target.value)
                review.reset()
              }}
            />
          </div>
          <Failure>{review.isError && messageOf(review.error)}</Failure>
          <button
            type="submit"
            className="btn main"
            disabled={review.isPending || (Boolean(thing) && text === undefined)}
          >
            {review.isPending ? 'Vérification par Kubernetes' : 'Voir l’aperçu'}
          </button>
        </form>
      )}
      {review.data && <ReviewDialog review={review.data} text={value} onBack={() => review.reset()} onDone={onClose} />}
    </section>
  )
}

const ACTS: Record<Edit['action'], string> = { create: 'sera créé', update: 'change', none: 'ne change pas' }

function ReviewDialog({
  review,
  text,
  onBack,
  onDone,
}: {
  review: Review
  text: string
  onBack: () => void
  onDone: () => void
}) {
  const queries = useQueryClient()
  const run = useSensitive({
    action: () => unwrap(api.POST('/api/desk/apply', { body: { text, print: review.print } })),
    onDone: () => {
      queries.invalidateQueries({ queryKey: ['desk'] })
      queries.invalidateQueries({ queryKey: ['desk-kinds'] })
      onDone()
    },
  })
  const idle = review.edits.every((e) => e.action === 'none' && e.notes.length === 0)
  return (
    <Dialog
      wide
      title="Aperçu"
      cancel="Corriger"
      onClose={onBack}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || idle}>
          {run.pending ? 'Application' : 'Appliquer'}
        </button>
      }
    >
      {idle && <p>Rien ne change.</p>}
      {review.edits.map((e) => (
        <section key={`${e.kind}/${e.space}/${e.name}`} className="edit">
          <h3>
            {e.kind} <span className="mono">{e.space ? `${e.space}/${e.name}` : e.name}</span> {ACTS[e.action]}
          </h3>
          {e.risks.map((r) => (
            <p key={r} className="note">
              {r}
            </p>
          ))}
          {e.notes.map((n) => (
            <p key={n} className="mute">
              {n}
            </p>
          ))}
          {e.action !== 'none' && <Diff before={e.before} after={e.after} />}
        </section>
      ))}
      {run.identity}
    </Dialog>
  )
}

export function Diff({ before, after }: { before: string; after: string }) {
  const lines = diffLines(before, after)
  if (lines.length === 0) return null
  return (
    <pre className="change">
      {lines.map((l, i) => (
        <span key={i} className={l.sign === '+' ? 'more' : l.sign === '-' ? 'less' : undefined}>
          {l.sign === '…' ? '…' : `${l.sign} ${l.text}`}
          {'\n'}
        </span>
      ))}
    </pre>
  )
}
