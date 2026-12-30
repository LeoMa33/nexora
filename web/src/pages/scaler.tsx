import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api, type Service, unwrap } from '../api/client'
import { useDesk } from '../lib/desk'
import { plural } from '../lib/format'
import { isDatabase } from '../lib/infra'
import { Dialog, Field } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

/** Kubernetes ajoute ou retire des répliques selon la charge. */
export function Scaler({ service: s }: { service: Service }) {
  const desk = useDesk()
  const [open, setOpen] = useState<'edit' | 'drop'>()
  const x = desk.data?.scalers.find((h) => h.service === s.id)
  if (!desk.data || (s.mode !== 'replicated' && !x)) return null
  const now = [
    x?.cpu ? `processeur ${x.cpuNow} % (visé ${x.cpu} %)` : '',
    x?.memory ? `mémoire ${x.memoryNow} % (visé ${x.memory} %)` : '',
  ].filter(Boolean)
  return (
    <section>
      <h3>Montée en charge</h3>
      {x ? (
        <>
          <p>
            De {x.min} à {plural(x.max, 'réplique')}, selon la charge.
          </p>
          <p className="mute">{x.problem || now.join(', ')}</p>
        </>
      ) : (
        <p className="mute">Nombre de répliques fixe.</p>
      )}
      <div className="acts">
        <button type="button" className="btn small" disabled={x?.custom} onClick={() => setOpen('edit')}>
          {x ? 'Changer' : 'Rendre automatique'}
        </button>
        {x && (
          <button type="button" className="btn small" onClick={() => setOpen('drop')}>
            Revenir à un nombre fixe
          </button>
        )}
      </div>
      {x?.custom && <p className="mute">Elle suit une mesure que Nexora n’affiche pas. Modifiez sa définition.</p>}
      {open && <ScalerDialog service={s} was={x} drop={open === 'drop'} onClose={() => setOpen(undefined)} />}
    </section>
  )
}

export const useScaled = (s?: Service) =>
  useDesk(s?.orchestrator === 'kubernetes').data?.scalers.some((h) => h.service === s?.id) ?? false

function ScalerDialog({
  service: s,
  was,
  drop,
  onClose,
}: {
  service: Service
  was?: { min: number; max: number; cpu: number; memory: number }
  drop: boolean
  onClose: () => void
}) {
  const queries = useQueryClient()
  const [min, setMin] = useState(String(was?.min ?? Math.max(1, s.desired)))
  const [max, setMax] = useState(String(was?.max ?? Math.max(3, s.desired + 2)))
  const [cpu, setCpu] = useState(was ? String(was.cpu || '') : '70')
  const [memory, setMemory] = useState(String(was?.memory || ''))
  const data = s.mounts.filter((m) => m.type === 'volume')
  const run = useSensitive({
    action: () =>
      drop
        ? unwrap(api.DELETE('/api/desk/scalers/{service}', { params: { path: { service: s.id } } }))
        : unwrap(
            api.PUT('/api/desk/scalers', {
              body: {
                service: s.id,
                min: Number(min),
                max: Number(max),
                cpu: Number(cpu || 0),
                memory: Number(memory || 0),
              },
            }),
          ),
    onDone: () => {
      queries.invalidateQueries({ queryKey: ['desk'] })
      onClose()
    },
  })
  return (
    <Dialog
      title={drop ? 'Revenir à un nombre fixe' : `Montée en charge de ${s.shortName}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          Appliquer
        </button>
      }
    >
      {drop ? (
        <p>
          {s.name} garde ses {plural(s.desired, 'réplique')} d’aujourd’hui. Vous en réglerez le nombre vous-même.
        </p>
      ) : (
        <>
          <p>Kubernetes ajoute des répliques quand la charge moyenne dépasse le seuil, et les retire ensuite.</p>
          <div className="two">
            <Field
              label="Au moins"
              type="number"
              min={1}
              max={500}
              required
              value={min}
              onChange={(e) => setMin(e.target.value)}
            />
            <Field
              label="Au plus"
              type="number"
              min={2}
              max={500}
              required
              value={max}
              onChange={(e) => setMax(e.target.value)}
            />
            <Field
              label="Processeur visé, en %"
              type="number"
              min={1}
              max={1000}
              value={cpu}
              onChange={(e) => setCpu(e.target.value)}
            />
            <Field
              label="Mémoire visée, en %"
              type="number"
              min={1}
              max={1000}
              value={memory}
              onChange={(e) => setMemory(e.target.value)}
              hint="Vide pour ne pas la suivre"
            />
          </div>
          <p className="mute">Le pourcentage porte sur la part réservée au service, égale à sa limite par défaut.</p>
          {(isDatabase(s) || data.length > 0) && (
            <p className="note">
              {isDatabase(s)
                ? 'Une base de données lancée en plusieurs répliques sur le même volume peut perdre des données.'
                : `Toutes les répliques écriront dans ${data.map((m) => m.source).join(', ')}. Vérifiez que l’application le permet.`}
            </p>
          )}
        </>
      )}
      {run.identity}
    </Dialog>
  )
}
