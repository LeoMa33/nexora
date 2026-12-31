import { describe, expect, it } from 'vitest'
import type { LinkUsage, Request, Traffic } from '../api/client'
import { barOf, delayText, errorText, fluxOf, rateText, scaleFor, sum } from './traffic'

const link = (x: Partial<LinkUsage>): LinkUsage => ({
  from: '',
  to: 'web',
  port: 80,
  protocol: 'http',
  perMinute: 0,
  bytes: 0,
  opened: 0,
  requests: 0,
  errors: 0,
  median: 0,
  slow: 0,
  ...x,
})

describe('trafic', () => {
  it('réunit les ports d’un même lien', () => {
    const live: Traffic = {
      on: true,
      at: '',
      kept: 1,
      lost: 0,
      fresh: [],
      links: [
        link({ perMinute: 6, requests: 30, errors: 3, median: 12 }),
        link({ port: 443, protocol: '', perMinute: 0, bytes: 100, median: 900 }),
        link({ from: 'npm', perMinute: 50 }),
      ],
    }
    const f = fluxOf(live, 'visiteurs', 'web')
    expect(f).toMatchObject({ perMinute: 6, bytes: 100, errors: 3, median: 12, protocols: ['http'] })
    expect(f && errorText(f)).toBe('3, soit 10 %')
    expect(fluxOf({ ...live, on: false }, 'visiteurs', 'web')).toBeUndefined()
    expect(sum([])).toMatchObject({ perMinute: 0, median: 0 })
  })
  it('garde un trait par requête tant que la carte reste lisible', () => {
    expect(scaleFor([])).toBe(1)
    expect(scaleFor([60, 120])).toBe(1)
    expect(scaleFor([6000])).toBe(40)
    expect(scaleFor([1_000_000])).toBe(5000)
    expect(scaleFor([99_000_000])).toBe(10_000)
  })
  it('écrit les débits et les durées simplement', () => {
    expect(rateText(0.4)).toBe('moins d’une requête par minute')
    expect(rateText(1)).toBe('1 requête par minute')
    expect(rateText(90)).toBe('90 requêtes par minute')
    expect(rateText(1200)).toBe('20 requêtes par seconde')
    expect(delayText(0.2)).toBe('moins de 1 ms')
    expect(delayText(2500)).toBe('2,5 s')
  })
  it('place chaque étape dans la durée totale', () => {
    const r = (at: string, took: number) => ({ at, took }) as Request
    const root = r('2026-01-01T10:00:00.000Z', 200)
    expect(barOf(root, root)).toEqual({ left: '0%', width: '100%' })
    expect(barOf(r('2026-01-01T10:00:00.100Z', 50), root)).toEqual({ left: '50%', width: '25%' })
  })
})
