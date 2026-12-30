import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf, type Service, unwrap } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { bytes, plural } from '../lib/format'
import { isRegistry } from '../lib/images'
import { Dialog, Failure, StateText, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Sweep = components['schemas']['Sweep']

/** Les registres qui tournent ici, dont Nexora peut vider les images supprimées. */
export function OwnRegistries() {
  const services = useLive((s) => s.view)?.services ?? []
  const [open, setOpen] = useState<Service>()
  const list = services.filter((s) => isRegistry(s.image))
  if (list.length === 0) return null
  return (
    <section>
      <h2>Registres installés ici</h2>
      <p className="mute">
        Supprimer une version ne rend pas sa place : le registre la garde jusqu’au passage de son nettoyeur.
      </p>
      <Table
        rows={list}
        id={(s) => s.id}
        empty=""
        columns={[
          { label: 'Service', cell: (s) => <b>{s.name}</b> },
          { label: 'Image', cell: (s) => <span className="mono">{s.image}</span> },
          { label: 'État', cell: (s) => <StateText service={s} /> },
          {
            label: 'Actions',
            width: '150px',
            cell: (s) => (
              <button type="button" className="btn small" disabled={s.running === 0} onClick={() => setOpen(s)}>
                Libérer la place
              </button>
            ),
          },
        ]}
      />
      {open && <SweepDialog service={open} onClose={() => setOpen(undefined)} />}
    </section>
  )
}

function SweepDialog({ service: s, onClose }: { service: Service; onClose: () => void }) {
  const [untagged, setUntagged] = useState(false)
  const [names, setNames] = useState(true)
  const [done, setDone] = useState<Sweep>()
  const ask = (apply: boolean) =>
    unwrap(api.POST('/api/services/{id}/sweep', { params: { path: { id: s.id } }, body: { apply, untagged, names } }))
  const plan = useQuery({
    queryKey: ['sweep', s.id, untagged],
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    enabled: !done,
    placeholderData: (old) => old,
    queryFn: () => ask(false),
  })
  const queries = useQueryClient()
  const run = useSensitive({
    action: () => ask(true).then(setDone),
    onDone: () => queries.invalidateQueries({ queryKey: ['shelf'] }),
  })
  const p = plan.data
  const nothing = p && p.blobs === 0 && p.images.length === 0
  const idle = nothing && !(names && p.empty.length > 0)
  const ready = p && !idle && p.kept.length === 0 && !plan.isFetching
  return (
    <Dialog
      title={`Libérer la place de ${s.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      cancel="Fermer"
      actions={
        !done && (
          <button type="submit" className="btn danger" disabled={run.pending || !ready}>
            {run.pending ? 'Nettoyage en cours' : 'Arrêter le registre et nettoyer'}
          </button>
        )
      }
    >
      {done ? (
        <p className="good">
          {done.bytes > 0 ? `${bytes(done.bytes)} libérés. ` : ''}
          {names && done.empty.length > 0 && `Noms retirés : ${done.empty.join(', ')}. `}Il reste {bytes(done.total)}{' '}
          d’images. Le registre redémarre.
        </p>
      ) : (
        <>
          <Failure>{plan.isError && messageOf(plan.error)}</Failure>
          {plan.isPending && <p>Le registre cherche ce qui ne sert plus. Il continue de tourner.</p>}
          {p && (
            <>
              <p>
                {nothing ? (
                  <>Rien à libérer. Les images occupent {bytes(p.total)}.</>
                ) : (
                  <>
                    <b>{bytes(p.bytes)}</b> à libérer sur {bytes(p.total)}, soit {plural(p.blobs, 'fichier')} dont plus
                    aucune image ne se sert.
                  </>
                )}
              </p>
              {p.untagged ? (
                <label className="check">
                  <input
                    type="checkbox"
                    checked={untagged}
                    disabled={plan.isFetching || run.pending}
                    onChange={(e) => setUntagged(e.target.checked)}
                  />
                  <span>
                    Retirer aussi les versions sans étiquette
                    <small className="mute">
                      {p.more > 0
                        ? `${bytes(p.more)} de plus : restes d’images supprimées ou remplacées`
                        : 'Restes d’images supprimées ou remplacées'}
                    </small>
                  </span>
                </label>
              ) : (
                <p className="mute">
                  Les versions sans étiquette restent : la version {p.version || 'installée'} du registre abîmerait les
                  images prévues pour plusieurs types de processeur. registry:3 sait le faire.
                </p>
              )}
              {p.images.length > 0 && (
                <details>
                  <summary>{plural(p.images.length, 'version sans étiquette', 'versions sans étiquette')}</summary>
                  <ul>
                    {p.images.map((i) => (
                      <li key={i} className="mono">
                        {i.replace(/@sha256:(.{12}).*/, ', $1')}
                      </li>
                    ))}
                  </ul>
                </details>
              )}
              {p.kept.length > 0 && (
                <Failure>
                  {plural(p.kept.length, 'version sert', 'versions servent')} encore à vos services ou à leur retour en
                  arrière : {p.kept.map((i) => i.replace(/@.*/, '')).join(', ')}. Décochez la case pour les garder.
                </Failure>
              )}
              {p.empty.length > 0 && (
                <label className="check">
                  <input
                    type="checkbox"
                    checked={names}
                    disabled={run.pending}
                    onChange={(e) => setNames(e.target.checked)}
                  />
                  <span>
                    Retirer {p.empty.length > 1 ? 'les noms d’image vides' : 'le nom d’image vide'}
                    <small className="mute">{p.empty.join(', ')}</small>
                  </span>
                </label>
              )}
              {!idle && (
                <p className="warn">
                  Le registre s’arrête pendant le nettoyage, puis redémarre. D’ici là, aucun envoi ni téléchargement
                  d’image ne passera. Les services déjà lancés continuent. La suppression est définitive.
                </p>
              )}
            </>
          )}
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
