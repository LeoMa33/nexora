import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { ago, percent, plural } from '../lib/format'
import { troubled } from '../lib/infra'
import { Dialog, Failure, Field, Page, StateText } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Report = components['schemas']['AlertsReport']
type Plan = Report['plan']
type Choice = Exclude<keyof Plan, 'delay'>

const CHOICES: [Choice, string, string][] = [
  ['service', 'Service en panne', 'Puis un message quand il fonctionne de nouveau'],
  [
    'update',
    'Mise à jour annulée, ou version prête à déployer',
    'Annulée par Swarm, ou prête depuis un dépôt Git que vous suivez',
  ],
  ['backup', 'Sauvegarde ou restauration en échec', 'Avec les volumes concernés'],
  ['night', 'Sauvegarde de nuit réussie', 'Un message chaque nuit'],
  ['task', 'Tâche planifiée ou entretien en échec', 'Et les nouvelles failles critiques trouvées la nuit'],
  ['server', 'Serveur ou agent qui ne répond plus', 'Puis un message à son retour'],
  ['disk', 'Disque presque plein', 'À partir de 90 % d’occupation'],
]

export function Alerts() {
  const queries = useQueryClient()
  const state = useQuery({
    queryKey: ['alerts'],
    queryFn: () => unwrap(api.GET('/api/alerts')),
    refetchInterval: 10_000,
  })
  const [open, setOpen] = useState<'plan' | 'test' | 'drop'>()
  const report = state.data
  const close = () => {
    setOpen(undefined)
    queries.invalidateQueries({ queryKey: ['alerts'] })
  }
  return (
    <Page title="Alertes" intro="Un message sur Discord quand quelque chose demande votre attention.">
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      <Now />
      {report && (
        <section className="vault">
          <h2>Discord</h2>
          {report.ready ? (
            <>
              <p>
                <b className={report.problem ? 'state bad' : 'state good'}>
                  {report.problem ? 'Dernier envoi en échec' : 'Activées'}
                </b>
                {report.sentAt && <span className="mute"> Dernier message envoyé {ago(report.sentAt)}.</span>}
              </p>
              {report.problem && (
                <div className="note">
                  <p>
                    {report.problem}
                    {report.waiting > 0 && ` ${plural(report.waiting, 'message')} en attente.`}
                  </p>
                </div>
              )}
              <ul className="plain">
                {CHOICES.map(([key, label]) => (
                  <li key={key} className={report.plan[key] ? '' : 'mute'}>
                    {label} : {report.plan[key] ? 'oui' : 'non'}
                  </li>
                ))}
              </ul>
            </>
          ) : (
            <p className="mute">Aucune alerte n’est envoyée pour l’instant.</p>
          )}
          <div className="acts">
            <button type="button" className={report.ready ? 'btn' : 'btn main'} onClick={() => setOpen('plan')}>
              {report.ready ? 'Régler' : 'Relier un salon Discord'}
            </button>
            {report.ready && (
              <>
                <button type="button" className="btn" onClick={() => setOpen('test')}>
                  Envoyer un essai
                </button>
                <button type="button" className="btn alert" onClick={() => setOpen('drop')}>
                  Désactiver
                </button>
              </>
            )}
          </div>
        </section>
      )}
      <Pulse />
      {report && open === 'plan' && <PlanDialog report={report} onClose={close} />}
      {open === 'test' && <TestDialog onClose={close} />}
      {open === 'drop' && <DropDialog onClose={close} />}
    </Page>
  )
}

/** Ce qui demande votre attention maintenant, alertes envoyées ou non. */
function Now() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  if (!view) return null
  const full = (id: string) => {
    const u = metrics?.nodes[id]
    return u?.diskTotal ? u.diskUsed / u.diskTotal : 0
  }
  const down = view.nodes.filter((n) => !n.ready)
  const heavy = view.nodes.filter((n) => n.ready && full(n.id) > 0.9)
  const bad = view.services.filter(troubled)
  return (
    <section>
      <h2>En ce moment</h2>
      {bad.length + down.length + heavy.length === 0 && <p className="good">Rien à signaler.</p>}
      <ul className="plain now">
        {down.map((n) => (
          <li key={n.id}>
            <Link to="/serveurs">{n.name}</Link> <span className="bad">ne répond plus</span>
          </li>
        ))}
        {heavy.map((n) => (
          <li key={n.id}>
            <Link to="/stockage">{n.name}</Link>{' '}
            <span className="warn">disque rempli à {percent(full(n.id) * 100)}</span>
          </li>
        ))}
        {bad.map((s) => (
          <li key={s.id}>
            <Link to="/" search={{ service: s.id }}>
              {s.name}
            </Link>{' '}
            <StateText service={s} />
            {s.issue && <small className="mute wrap">{s.issue}</small>}
          </li>
        ))}
      </ul>
    </section>
  )
}

/** Le seul moyen de savoir que tout le serveur est arrêté : quelqu'un d'autre s'en aperçoit. */
function Pulse() {
  const queries = useQueryClient()
  const [open, setOpen] = useState<'set' | 'drop'>()
  const state = useQuery({ queryKey: ['pulse'], queryFn: () => unwrap(api.GET('/api/pulse')), refetchInterval: 15_000 })
  const p = state.data
  if (!p) return <Failure>{state.isError && messageOf(state.error)}</Failure>
  return (
    <section className="vault">
      <h2>Si tout le serveur s’arrête</h2>
      <p>
        Nexora tourne sur le serveur qu’il surveille : si ce serveur s’arrête entièrement, il ne peut plus rien envoyer.
        Un service extérieur peut attendre son signal, et vous prévenir quand il cesse.
      </p>
      {p.host ? (
        <p>
          <b className={p.problem ? 'state bad' : 'state good'}>{p.problem ? 'Dernier signal en échec' : 'Activé'}</b>{' '}
          <span className="mute">
            Vers {p.host}, toutes les 5 minutes.{p.sentAt && ` Dernier signal ${ago(p.sentAt)}.`}
          </span>
        </p>
      ) : (
        <p className="mute">Aucun signal n’est envoyé pour l’instant.</p>
      )}
      <Failure>{p.host && p.problem}</Failure>
      <div className="acts">
        <button type="button" className="btn" onClick={() => setOpen('set')}>
          {p.host ? 'Changer d’adresse' : 'Envoyer un signal'}
        </button>
        {p.host && (
          <button type="button" className="btn alert" onClick={() => setOpen('drop')}>
            Arrêter
          </button>
        )}
      </div>
      {open && (
        <PulseDialog
          drop={open === 'drop'}
          onClose={() => {
            setOpen(undefined)
            queries.invalidateQueries({ queryKey: ['pulse'] })
          }}
        />
      )}
    </section>
  )
}

function PulseDialog({ drop, onClose }: { drop: boolean; onClose: () => void }) {
  const [address, setAddress] = useState('')
  const run = useSensitive({
    action: () =>
      drop ? unwrap(api.DELETE('/api/pulse')) : unwrap(api.PUT('/api/pulse', { body: { address: address.trim() } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={drop ? 'Arrêter le signal' : 'Envoyer un signal'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={drop ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {run.pending ? 'Essai en cours' : drop ? 'Arrêter' : 'Essayer et enregistrer'}
        </button>
      }
    >
      {drop ? (
        <p>
          Le service extérieur ne recevra plus rien : mettez aussi sa surveillance en pause, sinon il vous alertera.
        </p>
      ) : (
        <>
          <Field
            label="Adresse à appeler"
            type="password"
            autoComplete="off"
            required
            value={address}
            onChange={(e) => setAddress(e.target.value)}
            hint="Elle commence par https://. Nexora la garde chiffrée et ne l’affiche plus."
          />
          <p className="mute">
            Créez une surveillance de type « heartbeat » ou « push », chez Healthchecks.io ou Better Stack par exemple,
            ou avec un Uptime Kuma installé ailleurs. Réglez-la sur 5 minutes, avec 10 minutes de tolérance.
          </p>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function PlanDialog({ report, onClose }: { report: Report; onClose: () => void }) {
  const [plan, setPlan] = useState(report.plan)
  const [delay, setDelay] = useState(String(report.plan.delay))
  const [webhook, setWebhook] = useState('')
  const run = useSensitive({
    action: () =>
      unwrap(
        api.PUT('/api/alerts', {
          body: { plan: { ...plan, delay: Number(delay) }, webhook: webhook.trim() || undefined },
        }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={report.ready ? 'Régler les alertes' : 'Relier un salon Discord'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Enregistrer'}
        </button>
      }
    >
      <Field
        label={report.ready ? 'Nouvelle adresse du webhook' : 'Adresse du webhook'}
        type="password"
        autoComplete="off"
        spellCheck={false}
        required={!report.ready}
        placeholder={report.ready ? 'Laisser vide pour garder l’adresse actuelle' : ''}
        value={webhook}
        onChange={(e) => setWebhook(e.target.value)}
        hint="Dans Discord : Modifier le salon, Intégrations, Webhooks, puis Copier l’URL. Nexora y envoie un message pour vérifier, puis ne l’affiche plus jamais."
      />
      <fieldset className="checks ways whole">
        <legend>Me prévenir pour</legend>
        {CHOICES.map(([key, label, detail]) => (
          <label key={key} className="check">
            <input
              type="checkbox"
              checked={plan[key]}
              onChange={(e) => setPlan((p) => ({ ...p, [key]: e.target.checked }))}
            />
            <span>
              {label}
              <small className="mute">{detail}</small>
            </span>
          </label>
        ))}
      </fieldset>
      <Field
        label="Minutes d’attente avant d’annoncer une panne"
        type="number"
        min={0}
        max={60}
        required
        value={delay}
        onChange={(e) => setDelay(e.target.value)}
        hint="Un redémarrage normal passe ainsi inaperçu"
      />
      {run.identity}
    </Dialog>
  )
}

function TestDialog({ onClose }: { onClose: () => void }) {
  const run = useSensitive({ action: () => unwrap(api.POST('/api/alerts/test')), onDone: onClose })
  return (
    <Dialog
      title="Envoyer un essai"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Envoi' : 'Envoyer'}
        </button>
      }
    >
      <p>Un message d’essai part dans votre salon Discord.</p>
      {run.identity}
    </Dialog>
  )
}

function DropDialog({ onClose }: { onClose: () => void }) {
  const run = useSensitive({ action: () => unwrap(api.DELETE('/api/alerts')), onDone: onClose })
  return (
    <Dialog
      title="Désactiver les alertes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Désactiver'}
        </button>
      }
    >
      <p>Nexora n’envoie plus rien et oublie l’adresse du webhook. Vos choix d’alertes sont gardés.</p>
      {run.identity}
    </Dialog>
  )
}
