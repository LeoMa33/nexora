import { useState } from 'react'
import { type Draft, defaultsOf, inKube, joinCommand, probeHint, RELAUNCH, splitCommand } from '../lib/draft'
import { Field } from '../ui/parts'
import { Choice, type Part } from './Editor'

type Fine = Draft['fine']
type Probe = Fine['health']

const useFine = ({ form, set }: Part) => {
  const change = (p: Partial<Fine>) => set({ fine: { ...form.fine, ...p } })
  return { fine: form.fine, change, kube: inKube(form) }
}

const number = (v: string) => Math.max(0, Math.round(Number(v)) || 0)

/** Comment savoir si le service marche vraiment. */
export function Health({ form, set, start }: Part & { start: Draft }) {
  const { fine, change, kube } = useFine({ form, set })
  const h = fine.health
  const probe = (p: Partial<Probe>) => change({ health: { ...h, ...p } })
  const direct = h.test[0] === 'CMD'
  const [text, setText] = useState(() => (direct ? joinCommand(h.test.slice(1)) : (h.test[1] ?? '')))
  const write = (v: string, asList = direct) => {
    setText(v)
    probe({ test: asList ? ['CMD', ...splitCommand(v)] : ['CMD-SHELL', v] })
  }
  const web = form.ports.find((p) => p.protocol === 'tcp')?.target ?? 0
  const hint = probeHint(form.image, web)
  const pick = (kind: Probe['kind']) => {
    if (kind === start.fine.health.kind) return probe(start.fine.health)
    probe({
      kind,
      test: kind === 'command' ? ['CMD-SHELL', ''] : [],
      path: kind === 'http' ? '/' : '',
      port: kind === 'http' || kind === 'tcp' ? web : 0,
      restart: true,
    })
    setText('')
  }
  const options: [Probe['kind'], string][] = [
    ...(start.fine.health.kind === 'kept' ? ([['kept', 'Écrite à la main, gardée']] as [Probe['kind'], string][]) : []),
    ...(kube
      ? ([
          ...(form.version ? [] : [['auto', 'Automatique, quand le port répond']]),
          ['http', 'Une adresse web'],
          ['tcp', 'Un port ouvert'],
        ] as [Probe['kind'], string][])
      : ([['auto', 'Celle de l’image, si elle en a une']] as [Probe['kind'], string][])),
    ['command', 'Une commande dans le conteneur'],
    ['none', 'Aucune'],
  ]
  const active = h.kind === 'command' || h.kind === 'http' || h.kind === 'tcp'
  const usual = defaultsOf(form)
  return (
    <>
      <Choice label="Vérification" value={h.kind} options={options} onChange={(v) => pick(v as Probe['kind'])} />
      {h.kind === 'command' && (
        <>
          <Field
            label="Commande, qui échoue si le service ne va pas"
            className="mono"
            required
            spellCheck={false}
            value={text}
            onChange={(e) => write(e.target.value)}
          />
          {hint && text !== hint && (
            <button type="button" className="link mono" onClick={() => write(hint, false)}>
              {hint}
            </button>
          )}
        </>
      )}
      {(h.kind === 'http' || h.kind === 'tcp') && (
        <div className="two end">
          <Field
            label="Port"
            type="number"
            min={1}
            max={65535}
            required
            value={h.port || ''}
            onChange={(e) => probe({ port: number(e.target.value) })}
          />
          {h.kind === 'http' && (
            <Field
              label="Adresse"
              required
              pattern="/.*"
              title="Une adresse qui commence par /"
              value={h.path}
              onChange={(e) => probe({ path: e.target.value })}
            />
          )}
        </div>
      )}
      {active && (
        <>
          {kube && (
            <label className="check">
              <input type="checkbox" checked={h.restart} onChange={(e) => probe({ restart: e.target.checked })} />
              Relancer le service quand la vérification échoue
            </label>
          )}
          <div className="two end">
            {(
              [
                ['every', 'Toutes les, en secondes', usual.every],
                ['wait', 'Réponse sous, en secondes', usual.wait],
                ['tries', 'Échecs de suite avant d’agir', usual.tries],
                ['start', 'Délai pour démarrer, en secondes', 0],
              ] as const
            )
              .filter(([key]) => key !== 'start' || !kube || h.restart)
              .map(([key, label, base]) => (
                <Field
                  key={key}
                  label={label}
                  type="number"
                  min={0}
                  placeholder={String(base)}
                  value={h[key] || ''}
                  onChange={(e) => probe({ [key]: number(e.target.value) })}
                />
              ))}
          </div>
          <p className="mute">
            {form.file
              ? 'Docker signale un service en panne mais ne le relance pas.'
              : kube
                ? 'Le service ne reçoit des visites que si la vérification réussit.'
                : 'Swarm remplace une réplique qui échoue, et arrête une mise à jour qui ne démarre pas.'}
          </p>
        </>
      )}
    </>
  )
}

/** Ce que le programme a le droit de faire dans son conteneur. */
export function Rights({ form, set }: Part) {
  const { fine, change, kube } = useFine({ form, set })
  const [caps, setCaps] = useState(fine.capAdd.join(', '))
  const flag = (key: 'noNewPrivileges' | 'readOnly' | 'dropAll' | 'init', label: string) => (
    <label className="check">
      <input type="checkbox" checked={fine[key]} onChange={(e) => change({ [key]: e.target.checked })} />
      {label}
    </label>
  )
  const scratch = form.mounts.some((m) => m.target === '/tmp')
  return (
    <>
      {flag('noNewPrivileges', 'Empêcher un programme d’obtenir plus de droits')}
      {flag('readOnly', 'Interdire d’écrire hors des volumes')}
      {fine.readOnly && !scratch && (
        <p className="mute">
          Beaucoup d’applications écrivent dans /tmp.
          {form.file ? ' Prévoyez-lui un volume.' : ' Ajoutez-lui un dossier en mémoire, dans les volumes.'}
        </p>
      )}
      {flag('dropAll', 'Retirer tous les droits système')}
      {fine.dropAll && (
        <p className="mute">
          Une image qui démarre en administrateur peut en avoir besoin. Redonnez-lui alors les droits qui manquent.
        </p>
      )}
      {!kube && flag('init', 'Nettoyer les programmes laissés en arrière-plan')}
      <div className="two end">
        <Field
          label="Droits système ajoutés"
          className="mono"
          spellCheck={false}
          placeholder="NET_BIND_SERVICE"
          value={caps}
          onChange={(e) => {
            setCaps(e.target.value)
            change({ capAdd: e.target.value.split(/[\s,]+/).filter(Boolean) })
          }}
        />
        <Field
          label="Compte utilisé"
          className="mono"
          spellCheck={false}
          placeholder="celui de l’image"
          hint={kube ? 'Un numéro, comme 1000 ou 1000:1000' : undefined}
          value={fine.user}
          onChange={(e) => change({ user: e.target.value.trim() })}
        />
      </div>
    </>
  )
}

/** La part du serveur mise de côté, et le temps laissé pour s'arrêter. */
export function Reserve({ form, set }: Part) {
  const { fine, change, kube } = useFine({ form, set })
  const { reserved } = fine
  return (
    <div className="two end">
      <Field
        label="Mémoire réservée, en Mio"
        type="number"
        min={0}
        step="any"
        placeholder="aucune"
        value={reserved.memoryBytes / 2 ** 20 || ''}
        onChange={(e) =>
          change({ reserved: { ...reserved, memoryBytes: Math.round(Number(e.target.value) * 2 ** 20) } })
        }
      />
      {!form.file && (
        <Field
          label="Processeur réservé, en cœurs"
          type="number"
          min={0}
          step="any"
          placeholder="aucun"
          value={reserved.cpus || ''}
          onChange={(e) => change({ reserved: { ...reserved, cpus: Number(e.target.value) } })}
        />
      )}
      {!kube && (
        <Choice
          label="Relancer après un arrêt"
          value={fine.relaunch}
          options={Object.entries(RELAUNCH).map(([k, v]) => [k, v.replace(/^./, (c) => c.toUpperCase())])}
          onChange={(v) => change({ relaunch: v as Fine['relaunch'] })}
        />
      )}
      <Field
        label="Délai d’arrêt, en secondes"
        type="number"
        min={0}
        max={3600}
        placeholder={kube ? '30' : '10'}
        value={fine.grace || ''}
        onChange={(e) => change({ grace: number(e.target.value) })}
      />
    </div>
  )
}
