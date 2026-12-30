import { useMutation, useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { api, messageOf, type Service, unwrap } from '../api/client'
import { Dialog, Failure } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { RelaunchNote } from './manage'
import { Diff } from './objects'

/** La définition d'un service Swarm, au format Compose, modifiée à la main. */
export function DefinitionDialog({ service: s, onClose }: { service: Service; onClose: () => void }) {
  const id = useId()
  const [text, setText] = useState<string>()
  const params = { path: { id: s.id } }
  const paper = useQuery({
    queryKey: ['definition', s.id],
    gcTime: 0,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: () => unwrap(api.GET('/api/services/{id}/definition', { params })),
  })
  const before = paper.data?.text ?? ''
  const value = text ?? before
  const body = { text: value, version: paper.data?.version ?? 0 }
  const review = useMutation({
    mutationFn: () => unwrap(api.POST('/api/services/{id}/definition', { params, body: { ...body, apply: false } })),
  })
  const run = useSensitive({
    action: () => unwrap(api.POST('/api/services/{id}/definition', { params, body: { ...body, apply: true } })),
    onDone: onClose,
  })
  const plan = review.data
  if (plan)
    return (
      <Dialog
        wide
        title={`Appliquer à ${s.name}`}
        cancel="Corriger"
        onClose={() => review.reset()}
        onSubmit={run.submit}
        actions={
          <button type="submit" className="btn main" disabled={run.pending || !plan.changed}>
            {run.pending ? 'Application' : 'Appliquer'}
          </button>
        }
      >
        {plan.changed ? <Diff before={before} after={value} /> : <p>Rien ne change pour ce service.</p>}
        {plan.notes.map((n) => (
          <p key={n} className="note">
            {n}
          </p>
        ))}
        {plan.changed &&
          (plan.restarts ? (
            <RelaunchNote services={[{ ...s, relaunch: plan.relaunch }]} />
          ) : (
            <p className="mute">Ces changements ne relancent pas les copies en place.</p>
          ))}
        {plan.changed && s.stack && (
          <p className="mute">
            Votre fichier de stack n’est pas modifié. Si un redéploiement annule ces changements, Nexora vous proposera
            de les remettre.
          </p>
        )}
        {run.identity}
      </Dialog>
    )
  return (
    <Dialog
      wide
      title={`Définition de ${s.name}`}
      onClose={onClose}
      onSubmit={() => review.mutate()}
      actions={
        <button type="submit" className="btn main" disabled={review.isPending || value === before}>
          {review.isPending ? 'Vérification' : 'Voir l’aperçu'}
        </button>
      }
    >
      {paper.isPending && <p className="mute">Lecture de la définition.</p>}
      <Failure>{paper.isError && messageOf(paper.error)}</Failure>
      {paper.data && (
        <>
          <p className="mute">
            Au format Compose, pour ce que la fiche ne règle pas.
            {paper.data.masked &&
              ' Laissez « valeur masquée » pour garder une valeur, ou écrivez la nouvelle à la place.'}
          </p>
          <div className="field">
            <label htmlFor={id}>Définition</label>
            <textarea
              id={id}
              className="mono paper tall"
              spellCheck={false}
              required
              value={value}
              onChange={(e) => {
                setText(e.target.value)
                review.reset()
              }}
            />
          </div>
          <Failure>{review.isError && messageOf(review.error)}</Failure>
        </>
      )}
    </Dialog>
  )
}
