import type { View } from '../api/client'

type Move = View['moves'][number]

export const STEPS: Record<Move['state'], { label: string; tone: 'good' | 'warn' | 'bad' | 'idle'; text: string }> = {
  copying: { label: 'copie', tone: 'warn', text: 'La copie n’est pas terminée. Retirez-la, puis recommencez.' },
  trial: {
    label: 'essai',
    tone: 'idle',
    text: 'La copie est prête et Swarm sert toujours vos visiteurs. Essayez-la, puis basculez.',
  },
  switching: { label: 'bascule', tone: 'warn', text: 'La bascule s’est arrêtée en route. Revenez à Swarm.' },
  routing: { label: 'bascule', tone: 'warn', text: 'NPM n’a pas fini de changer de cible. Revenez à Swarm.' },
  live: {
    label: 'Kubernetes sert',
    tone: 'good',
    text: 'Kubernetes sert vos visiteurs. Les originaux sont à l’arrêt dans Swarm, prêts à reprendre.',
  },
  returning: { label: 'retour', tone: 'warn', text: 'Le retour s’est arrêté en route. Relancez-le.' },
  ending: { label: 'copie retirée', tone: 'warn', text: 'La copie a été retirée. Swarm n’a pas été touché.' },
}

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
  view.moves.find((m) => m.services.some((x) => x.from === s.id || x.to === s.id))
