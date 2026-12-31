import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { ago, dateTime } from '../lib/format'
import { isRegistry } from '../lib/images'
import { lasted, saySchedule } from '../lib/schedule'
import { Dialog, Failure, Table } from '../ui/parts'
import { SchedulePicker } from '../ui/Schedule'
import { useSensitive } from '../ui/sensitive'

type Duty = components['schemas']['Duty']

const WORDS: Record<Duty['kind'], { name: string; what: string; on: string }> = {
  disk: {
    name: 'Nettoyer le disque',
    what: 'Supprime les images dont aucun service ne se sert. Reste toujours la plus récente de chacune, celles construites ici et les volumes.',
    on: 'Nettoyer à heure fixe',
  },
  sweep: {
    name: 'Nettoyer un registre',
    what: 'Rend la place des images supprimées. Le registre s’arrête le temps du nettoyage.',
    on: 'Nettoyer à heure fixe',
  },
  scan: {
    name: 'Chercher les failles',
    what: 'Revérifie toutes les images en service, avec les failles connues du jour.',
    on: 'Chercher à heure fixe',
  },
}

/** Ce que Nexora sait faire seul, quand on le lui demande. */
export function Duties() {
  const queries = useQueryClient()
  const services = useLive((s) => s.view)?.services ?? []
  const [open, setOpen] = useState<{ duty: Duty; now?: boolean }>()
  const list = useQuery({ queryKey: ['duties'], queryFn: () => unwrap(api.GET('/api/duties')), refetchInterval: 5000 })
  const hasRegistry = services.some((s) => isRegistry(s.image))
  const rows = (list.data ?? []).filter((d) => d.kind !== 'sweep' || hasRegistry || d.plan.on)
  return (
    <section>
      <h2>Entretien fait par Nexora</h2>
      <p className="mute">
        Rien ne part seul tant que vous ne l’avez pas activé. Un échec vous est signalé sur Discord.
      </p>
      <Failure>{list.isError && messageOf(list.error)}</Failure>
      <Table
        rows={rows}
        id={(d) => d.kind}
        empty=""
        columns={[
          {
            label: 'Travail',
            width: '34%',
            cell: (d) => (
              <span>
                <b>{WORDS[d.kind].name}</b>
                <small className="mute wrap">{WORDS[d.kind].what}</small>
              </span>
            ),
          },
          {
            label: 'Quand',
            cell: (d) =>
              d.plan.on ? (
                <span>
                  {saySchedule(d.plan.schedule)}
                  {d.next && <small className="mute">Prochain : {dateTime(d.next)}</small>}
                </span>
              ) : (
                <span className="mute">Désactivé</span>
              ),
          },
          {
            label: 'Dernier passage',
            cell: (d) =>
              d.running ? (
                <span className="state good">En cours</span>
              ) : d.last ? (
                <span>
                  <span className={d.last.good ? 'state good' : 'state bad'}>{d.last.good ? 'Réussi' : 'Échoué'}</span>
                  <small className="mute" title={dateTime(d.last.at)}>
                    {ago(d.last.at)}, en {lasted(d.last.at, d.last.end)}
                  </small>
                  <small className="wrap">{d.last.text}</small>
                </span>
              ) : (
                <span className="mute">jamais</span>
              ),
          },
          {
            label: 'Actions',
            width: '260px',
            cell: (d) => (
              <span className="acts">
                <button
                  type="button"
                  className="btn small"
                  disabled={d.running || (d.kind === 'sweep' && !d.plan.service)}
                  onClick={() => setOpen({ duty: d, now: true })}
                >
                  Lancer
                </button>
                <button type="button" className="btn small" onClick={() => setOpen({ duty: d })}>
                  Régler
                </button>
              </span>
            ),
          },
        ]}
      />
      {open && (
        <DutyDialog
          duty={open.duty}
          now={open.now ?? false}
          registries={services.filter((s) => isRegistry(s.image)).map((s) => s.name)}
          onClose={() => {
            setOpen(undefined)
            queries.invalidateQueries({ queryKey: ['duties'] })
          }}
        />
      )}
    </section>
  )
}

function DutyDialog({
  duty: d,
  now,
  registries,
  onClose,
}: {
  duty: Duty
  now: boolean
  registries: string[]
  onClose: () => void
}) {
  const id = useId()
  const [plan, setPlan] = useState({
    ...d.plan,
    on: d.plan.on || !d.last,
    service: d.plan.service || registries[0] || '',
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone || d.plan.zone,
  })
  const params = { path: { kind: d.kind } }
  const run = useSensitive({
    action: () =>
      now
        ? unwrap(api.POST('/api/duties/{kind}/run', { params }))
        : unwrap(api.PUT('/api/duties/{kind}', { params, body: plan })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={WORDS[d.kind].name}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {now ? 'Lancer maintenant' : 'Enregistrer'}
        </button>
      }
    >
      {now ? (
        <p>
          {d.kind === 'sweep'
            ? `S’il y a de la place à rendre, ${d.plan.service} s’arrête pendant le nettoyage : aucun envoi ni téléchargement d’image ne passera. La suppression est définitive.`
            : d.kind === 'disk'
              ? 'Chaque serveur est nettoyé maintenant. Une image supprimée se télécharge de nouveau au besoin.'
              : 'Toutes les images en service sont vérifiées l’une après l’autre. Cela peut prendre plusieurs minutes, vos services continuent.'}
        </p>
      ) : (
        <>
          <label className="check">
            <input type="checkbox" checked={plan.on} onChange={(e) => setPlan({ ...plan, on: e.target.checked })} />
            <span>
              {WORDS[d.kind].on}
              <small className="mute">{WORDS[d.kind].what}</small>
            </span>
          </label>
          {d.kind === 'sweep' && (
            <>
              <div className="field">
                <label htmlFor={id}>Registre</label>
                <select id={id} value={plan.service} onChange={(e) => setPlan({ ...plan, service: e.target.value })}>
                  {[...new Set([plan.service, ...registries])].filter(Boolean).map((n) => (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  ))}
                </select>
              </div>
              <label className="check">
                <input
                  type="checkbox"
                  checked={plan.untagged}
                  onChange={(e) => setPlan({ ...plan, untagged: e.target.checked })}
                />
                <span>
                  Retirer aussi les versions sans étiquette
                  <small className="mute">
                    Les restes d’images remplacées. Si un service se sert encore de l’une d’elles, rien n’est supprimé.
                  </small>
                </span>
              </label>
            </>
          )}
          {plan.on && <SchedulePicker value={plan.schedule} onChange={(schedule) => setPlan({ ...plan, schedule })} />}
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
