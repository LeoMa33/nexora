import { create } from 'zustand'
import type { Metrics, Traffic, View } from './client'

type Live = {
  view: View | null
  metrics: Metrics | null
  /** Ce que la mesure du trafic a vu. */
  traffic: Traffic | null
  /** Le flux avec Nexora est ouvert. */
  connected: boolean
  /** Heure de la coupure, pour dater le dernier état connu. */
  lostAt: Date | null
}

export const useLive = create<Live>(() => ({
  view: null,
  metrics: null,
  traffic: null,
  connected: false,
  lostAt: null,
}))

const RETRY = 3000

/** Ouvre le flux et le rouvre après une coupure. Renvoie de quoi l'arrêter. */
export function openStream(onDenied: () => void): () => void {
  let source: EventSource | null = null
  let timer: ReturnType<typeof setTimeout> | undefined
  let stopped = false

  const open = () => {
    source = new EventSource('/api/stream')
    source.onopen = () => useLive.setState({ connected: true, lostAt: null })
    source.addEventListener('view', (e) => useLive.setState({ view: JSON.parse(e.data) }))
    source.addEventListener('metrics', (e) => useLive.setState({ metrics: JSON.parse(e.data) }))
    source.addEventListener('traffic', (e) => useLive.setState({ traffic: JSON.parse(e.data) }))
    source.onerror = async () => {
      source?.close()
      useLive.setState((s) => ({ connected: false, lostAt: s.lostAt ?? new Date() }))
      // EventSource cache le code de la réponse : demander si la session a expiré.
      const denied = await fetch('/api/session')
        .then((r) => (r.ok ? r.json() : null))
        .then((s) => s !== null && s.state !== 'ok')
        .catch(() => false)
      if (stopped) return
      if (denied) onDenied()
      else timer = setTimeout(open, RETRY)
    }
  }
  open()
  return () => {
    stopped = true
    clearTimeout(timer)
    source?.close()
    useLive.setState({ view: null, metrics: null, traffic: null, connected: false, lostAt: null })
  }
}
