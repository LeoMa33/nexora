const nf = (digits: number) => new Intl.NumberFormat('fr-FR', { maximumFractionDigits: digits })

export function bytes(n: number): string {
  const units = ['o', 'Kio', 'Mio', 'Gio', 'Tio']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${nf(i > 2 && n < 100 ? 1 : 0).format(n)} ${units[i]}`
}

export const percent = (n: number) => `${nf(n < 10 ? 1 : 0).format(n)} %`
export const plural = (n: number, one: string, many = `${one}s`) => `${nf(0).format(n)} ${n > 1 ? many : one}`

/** Les dates absentes arrivent sous la forme de l'an 1. */
export const known = (iso: string) => new Date(iso).getFullYear() > 1970

export const time = (d: Date) =>
  d.toLocaleTimeString('fr-FR', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
export const dateTime = (iso: string) =>
  new Date(iso).toLocaleString('fr-FR', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })

export function ago(iso: string, now = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000))
  if (s < 60) return 'à l’instant'
  if (s < 3600) return `il y a ${Math.floor(s / 60)} min`
  if (s < 86400) return `il y a ${Math.floor(s / 3600)} h`
  return `il y a ${plural(Math.floor(s / 86400), 'jour')}`
}
