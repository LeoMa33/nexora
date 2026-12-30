export const DAYS = ['dimanche', 'lundi', 'mardi', 'mercredi', 'jeudi', 'vendredi', 'samedi']

export type Every = 'demand' | 'minutes' | 'hours' | 'day' | 'week' | 'month' | 'cron'
/** Un horaire tel qu'on le choisit à l'écran. */
export type Rhythm = { every: Every; step: number; time: string; day: number; date: number; cron: string }

const START: Rhythm = { every: 'day', step: 15, time: '03:30', day: 1, date: 1, cron: '' }

/** Retrouve le choix d'origine derrière un horaire cron. */
export function readSchedule(cron: string): Rhythm {
  if (!cron) return { ...START, every: 'demand' }
  const out = { ...START, cron }
  const [m = '', h = '', d = '', month = '', w = '', more] = cron.trim().split(/\s+/)
  const number = (x: string) => /^\d{1,2}$/.test(x)
  if (more !== undefined || month !== '*') return { ...out, every: 'cron' }
  const step = m.match(/^\*\/(\d{1,2})$/)
  if (step && h === '*' && d === '*' && w === '*' && 60 % Number(step[1]) === 0)
    return { ...out, every: 'minutes', step: Number(step[1]) }
  if (number(m) && h === '*' && d === '*' && w === '*') return { ...out, every: Number(m) === 0 ? 'hours' : 'cron' }
  if (!number(m) || !number(h)) return { ...out, every: 'cron' }
  out.time = `${h.padStart(2, '0')}:${m.padStart(2, '0')}`
  if (d === '*' && w === '*') return { ...out, every: 'day' }
  if (d === '*' && /^[0-7]$/.test(w)) return { ...out, every: 'week', day: Number(w) % 7 }
  if (number(d) && w === '*') return { ...out, every: 'month', date: Number(d) }
  return { ...out, every: 'cron' }
}

export function writeSchedule(r: Rhythm): string {
  const [h, m] = r.time.split(':').map(Number)
  const at = `${m} ${h}`
  switch (r.every) {
    case 'demand':
      return ''
    case 'minutes':
      return `*/${r.step} * * * *`
    case 'hours':
      return '0 * * * *'
    case 'day':
      return `${at} * * *`
    case 'week':
      return `${at} * * ${r.day}`
    case 'month':
      return `${at} ${r.date} * *`
    case 'cron':
      return r.cron.trim()
  }
}

/** « Chaque lundi à 08:00 ». */
export function sayRhythm(r: Rhythm): string {
  switch (r.every) {
    case 'demand':
      return 'À la demande'
    case 'minutes':
      return r.step === 1 ? 'Chaque minute' : `Toutes les ${r.step} minutes`
    case 'hours':
      return 'Toutes les heures'
    case 'day':
      return `Chaque jour à ${r.time}`
    case 'week':
      return `Chaque ${DAYS[r.day]} à ${r.time}`
    case 'month':
      return `Le ${r.date === 1 ? '1er' : r.date} du mois à ${r.time}`
    case 'cron':
      return r.cron
  }
}
export const saySchedule = (cron: string) => sayRhythm(readSchedule(cron))

/** « 12 s », « 4 min » ou « 2 h 05 ». */
export function lasted(from: string, to: string): string {
  const s = Math.max(0, Math.round((Date.parse(to) - Date.parse(from)) / 1000))
  if (s < 60) return `${s} s`
  if (s < 3600) return `${Math.round(s / 60)} min`
  return `${Math.floor(s / 3600)} h ${String(Math.floor((s % 3600) / 60)).padStart(2, '0')}`
}
