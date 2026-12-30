import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, type Service, unwrap } from '../api/client'
import { useLive } from '../api/live'
import { type Advice, adviceFor, changesOf, toDraft, toForm } from '../lib/draft'
import { plural } from '../lib/format'
import { type Finding, findings, useIgnored } from '../lib/security'
import { Dialog, Failure, Page, ServiceLogo } from '../ui/parts'
import { Review } from './Editor'
import { useScans } from './flaws'

const GROUPS: [Advice['tone'], string, string][] = [
  ['bad', 'À corriger', 'à corriger'],
  ['warn', 'À améliorer', 'à améliorer'],
  ['info', 'Bon à savoir', 'bon à savoir'],
]

/** Les bonnes pratiques que les services en place ne suivent pas encore. */
export function Security() {
  const view = useLive((s) => s.view)
  const scans = useScans().list.data
  const ignored = useIgnored()
  const [fixing, setFixing] = useState<Finding>()
  if (!view || !ignored.ready) return null
  const all = findings(view, scans ?? [])
  const skipped = all.filter((x) => ignored.list.includes(x.key))
  const list = all.filter((x) => !ignored.list.includes(x.key))
  const toggle = (x: Finding, on: boolean) => ignored.set.mutate({ service: x.service.name, advice: x.id, ignored: on })
  return (
    <Page title="Sécurité" intro="Des conseils sur vos services en place. Rien ne s’applique sans votre accord.">
      <div className="tally">
        {GROUPS.map(([tone, , label]) => (
          <p key={tone} className={tone}>
            <b>{list.filter((x) => x.tone === tone).length}</b> {label}
          </p>
        ))}
      </div>
      <Failure>{ignored.set.isError && messageOf(ignored.set.error)}</Failure>
      {list.length === 0 && <p className="state good">Tous les conseils sont suivis ou écartés.</p>}
      {GROUPS.map(([tone, title]) => {
        const rows = list.filter((x) => x.tone === tone)
        if (rows.length === 0) return null
        const kinds = tone === 'info' ? [...new Set(rows.map((x) => x.id))] : []
        return (
          <section key={tone}>
            <h2>{title}</h2>
            {tone === 'info'
              ? kinds.map((id) => {
                  const same = rows.filter((x) => x.id === id)
                  return (
                    <details key={id} className="findings">
                      <summary>
                        {KIND[id] ?? same[0]?.title}
                        <span>{plural(same.length, 'service')}</span>
                      </summary>
                      <div>
                        {same.map((x) => (
                          <Row key={x.key} finding={x} onFix={setFixing} onIgnore={() => toggle(x, true)} />
                        ))}
                      </div>
                    </details>
                  )
                })
              : rows.map((x) => <Row key={x.key} finding={x} onFix={setFixing} onIgnore={() => toggle(x, true)} />)}
          </section>
        )
      })}
      {skipped.length > 0 && (
        <details className="findings">
          <summary>
            Conseils écartés
            <span>{skipped.length}</span>
          </summary>
          <div>
            {skipped.map((x) => (
              <div key={x.key} className="finding">
                <ServiceLogo service={x.service} size={34} />
                <div>
                  <b>{x.title}</b>
                  <small className="mute">{x.service.name}</small>
                </div>
                <span className="acts">
                  <button type="button" className="btn small" onClick={() => toggle(x, false)}>
                    Reprendre
                  </button>
                </span>
              </div>
            ))}
          </div>
        </details>
      )}
      {fixing && <Fix finding={fixing} onClose={() => setFixing(undefined)} />}
    </Page>
  )
}

/** Un nom commun aux conseils qui citent leur service dans leur titre. */
const KIND: Record<string, string> = {
  'env-gardees': 'Valeur sensible en clair dans la définition',
}

function Row({ finding: x, onFix, onIgnore }: { finding: Finding; onFix: (x: Finding) => void; onIgnore: () => void }) {
  return (
    <div className="finding">
      <ServiceLogo service={x.service} size={40} />
      <div>
        <b className={x.tone}>{x.title}</b>
        <small className="mute">{x.service.name}</small>
        <p>{x.text}</p>
      </div>
      <span className="acts">
        <button type="button" className="btn small" onClick={onIgnore}>
          Ignorer
        </button>
        {x.fix ? (
          <button type="button" className="btn small main" onClick={() => onFix(x)}>
            {x.fix.label}
          </button>
        ) : (
          <Link to="/" search={{ service: x.service.id }} className="btn small">
            Ouvrir la fiche
          </Link>
        )}
      </span>
    </div>
  )
}

/** Applique un conseil aux réglages réels du service, après l'aperçu habituel. */
function Fix({ finding: x, onClose }: { finding: Finding; onClose: () => void }) {
  const view = useLive((s) => s.view)
  const s: Service = x.service
  const draft = useQuery({
    queryKey: ['draft', s.id, 'conseil'],
    gcTime: 0,
    staleTime: Number.POSITIVE_INFINITY,
    retry: false,
    queryFn: () => unwrap(api.GET('/api/services/{id}/draft', { params: { path: { id: s.id } } })),
  })
  if (!view) return null
  const form = draft.data && toForm(draft.data)
  const fix = form && adviceFor(form, view).find((a) => a.id === x.id)?.fix
  if (draft.data && form && fix) {
    const next = fix.apply(form)
    const network = (id: string) => view.networks.find((n) => n.id === id)?.name ?? id
    return (
      <Review
        id={s.id}
        draft={toDraft(next)}
        changes={changesOf(draft.data, toDraft(next), network)}
        alerts={[]}
        onClose={onClose}
        onDone={onClose}
      />
    )
  }
  return (
    <Dialog title={x.title} cancel="Fermer" onClose={onClose} onSubmit={onClose} actions={null}>
      {draft.isPending && <p className="mute">Lecture des réglages de {s.name}.</p>}
      <Failure>{draft.isError && messageOf(draft.error)}</Failure>
      {draft.data && !fix && <p>Nexora ne peut pas l’appliquer seul à ce service. Réglez-le depuis sa fiche.</p>}
    </Dialog>
  )
}
