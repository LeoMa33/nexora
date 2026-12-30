import { api, type LinkWork, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'

const WORDS = {
  link: { running: 'Création du lien', done: 'Lien créé', failed: 'Lien non créé' },
  repair: { running: 'Réparation du lien', done: 'Lien réparé', failed: 'Lien non réparé' },
  cut: { running: 'Coupure du lien', done: 'Lien coupé', failed: 'Lien non coupé' },
  network: { running: 'Modification du réseau', done: 'Réseau modifié', failed: 'Réseau non modifié' },
} as const

export const workWords = (w: LinkWork) => WORDS[w.kind][w.state]

/** Les changements de liens en cours, visibles de toutes les pages jusqu'à leur issue. */
export function Works() {
  const view = useLive((s) => s.view)
  if (!view || view.works.length === 0) return null
  return (
    <div className="works" role="status">
      {view.works.map((w) => (
        <Notice key={w.id} work={w} view={view} />
      ))}
    </div>
  )
}

function Notice({ work: w, view }: { work: LinkWork; view: View }) {
  const service = (id: string) => view.services.find((s) => s.id === id)
  const [from, to] = [service(w.from), service(w.to)]
  const restarting = w.services.some((id) => service(id)?.orchestrator === 'swarm')
  return (
    <div className={`work ${w.state}`}>
      <i aria-hidden="true" />
      <div>
        <b>
          {workWords(w)}
          {from && to ? ` entre ${from.name} et ${to.name}` : ` ${w.name}`}
        </b>
        {w.state === 'running' && (
          <span>
            {restarting
              ? 'Swarm relance les services, puis Nexora vérifie. Une minute au plus.'
              : 'Nexora vérifie que Docker a bien appliqué le changement.'}
          </span>
        )}
        {w.problem && <span>{w.problem}</span>}
      </div>
      {w.state === 'failed' && (
        <button
          type="button"
          className="btn small"
          onClick={() => unwrap(api.DELETE('/api/works/{id}', { params: { path: { id: w.id } } })).catch(() => {})}
        >
          Fermer
        </button>
      )}
    </div>
  )
}
