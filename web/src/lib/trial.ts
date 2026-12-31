import type { Service, View } from '../api/client'

export type Trial = NonNullable<Service['trial']>
export type Mode = Trial['mode']

/** Les parts de visiteurs proposées pendant un canary. */
export const SHARES = [5, 10, 25, 50, 100]
export const nextShare = (share: number) => SHARES.find((x) => x > share)

/** Les deux versions d'un service, vues depuis la fiche de l'une ou de l'autre. */
export function trialOf(view: View, s: Service): { old?: Service; next: Service; trial: Trial } | undefined {
  const next = s.trial ? s : view.services.find((x) => x.trial?.of === s.id)
  if (!next?.trial) return undefined
  return { old: view.services.find((x) => x.id === next.trial?.of), next, trial: next.trial }
}

export function titleOf(t: Trial): string {
  if (t.step === 'end') return 'Fin de la mise à jour'
  if (t.halted) return 'Nouvelle version arrêtée'
  if (t.step === 'start') return 'La nouvelle version démarre'
  if (t.mode === 'canary') return 'Canary en cours'
  return t.share > 0 ? 'Bascule faite' : 'Blue-green : la nouvelle version attend'
}
