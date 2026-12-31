import type { Service, View } from '../api/client'
import { isNPM } from './infra'

type Move = View['moves'][number]

type Step = { label: string; tone: 'good' | 'warn' | 'bad' | 'idle'; text: string }

/** Le nom d'un orchestrateur dans une phrase. */
export const placeOf = (kind: string) => (kind === 'compose' ? 'Compose' : kind === 'swarm' ? 'Swarm' : 'Kubernetes')

/** Un volume sans nom porte 64 caractères au hasard : les douze premiers suffisent. */
export const volumeName = (name: string) => name.replace(/^([0-9a-f]{12})[0-9a-f]{52}$/, '$1 (sans nom)')

/** Ce que dit un passage à cette étape. */
export function stepOf(m: Move): Step {
  const from = placeOf(m.source)
  if (m.target === 'swarm') return raised[m.state] ?? moved(from)[m.state]
  return moved(from)[m.state]
}

const raised: Partial<Record<Move['state'], Step>> = {
  copying: { label: 'préparation', tone: 'warn', text: 'Nexora prépare Swarm. Compose sert toujours vos visiteurs.' },
  switching: { label: 'bascule', tone: 'warn', text: 'La bascule s’est arrêtée en route. Revenez à Compose.' },
  live: {
    label: 'Swarm sert',
    tone: 'good',
    text: 'Swarm sert vos visiteurs, avec les mêmes volumes. Les anciens conteneurs sont à l’arrêt. Ne relancez pas ce projet avec « docker compose up » ni depuis Portainer.',
  },
  ending: { label: 'sans effet', tone: 'warn', text: 'Le passage n’a pas abouti. Compose a repris.' },
}

const moved = (from: string): Record<Move['state'], Step> => ({
  copying: { label: 'copie', tone: 'warn', text: 'La copie n’est pas terminée. Retirez-la, puis recommencez.' },
  trial: {
    label: 'essai',
    tone: 'idle',
    text: `La copie est prête et ${from} sert toujours vos visiteurs. Essayez-la, puis basculez.`,
  },
  switching: { label: 'bascule', tone: 'warn', text: `La bascule s’est arrêtée en route. Revenez à ${from}.` },
  routing: { label: 'bascule', tone: 'warn', text: `NPM n’a pas fini de changer de cible. Revenez à ${from}.` },
  live: {
    label: 'Kubernetes sert',
    tone: 'good',
    text: `Kubernetes sert vos visiteurs. Les originaux sont à l’arrêt dans ${from}, prêts à reprendre.`,
  },
  returning: { label: 'retour', tone: 'warn', text: 'Le retour s’est arrêté en route. Relancez-le.' },
  ending: { label: 'copie retirée', tone: 'warn', text: `La copie a été retirée. ${from} n’a pas été touché.` },
})

/** La commande qui amène la copie sur l'ordinateur de l'utilisateur, sans rien ouvrir à Internet. */
export function trialCommand(view: View, move: Move): string {
  const ways = view.doors.filter((d) => move.services.some((s) => s.try && s.to === d.service) && !d.public && d.host)
  const used = new Set<number>()
  const parts = ways.map((d) => {
    // Un port sous 1024 demande les droits d'administration sur le PC.
    let local = d.port < 1024 ? d.port + 8000 : d.port
    while (used.has(local)) local++
    used.add(local)
    return `-L ${local}:${d.host}:${d.port}`
  })
  return parts.length ? `ssh -N ${parts.join(' ')} utilisateur@serveur` : ''
}

/** Le passage où ce service est pris, d'un côté ou de l'autre. */
export const movingOf = (view: View, s: { id: string }) =>
  view.moves.find((m) => m.state !== 'ending' && m.services.some((x) => x.from === s.id || x.to === s.id))

/**
 * Les NPM à régler. Pendant un transfert, l'original et sa copie se ressemblent :
 * seul celui qui sert les visiteurs compte.
 */
export function keepersOf(view: View): Service[] {
  const idle = new Set(
    view.moves.flatMap((m) =>
      m.services.map((x) => (['live', 'returning', 'routing'].includes(m.state) ? x.from : x.to)),
    ),
  )
  return view.services.filter((s) => isNPM(s) && !idle.has(s.id))
}

const down = (code: number) => code === 0 || (code >= 502 && code <= 504)

/** Ce que le contrôle des sites a donné, ou rien s'il n'a pas eu lieu. */
export function sitesOf(move: Move) {
  const asked = move.sites.filter((s) => s.before >= 0 && s.after >= 0)
  const lost = asked.filter((s) => down(s.after) && !down(s.before))
  const dead = asked.filter((s) => down(s.before))
  return { live: asked.length - dead.length, lost, dead }
}
