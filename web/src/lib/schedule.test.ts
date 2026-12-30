import { expect, it } from 'vitest'
import { lasted, readSchedule, saySchedule, writeSchedule } from './schedule'

it('dit un horaire en français et le réécrit à l’identique', () => {
  const cases = {
    '': 'À la demande',
    '*/1 * * * *': 'Chaque minute',
    '*/5 * * * *': 'Toutes les 5 minutes',
    '0 * * * *': 'Toutes les heures',
    '30 3 * * *': 'Chaque jour à 03:30',
    '0 8 * * 1': 'Chaque lundi à 08:00',
    '0 4 1 * *': 'Le 1er du mois à 04:00',
    '0 4 15 * *': 'Le 15 du mois à 04:00',
    '0 9-17 * * 1-5': '0 9-17 * * 1-5',
    '15 * * * *': '15 * * * *',
    '*/7 * * * *': '*/7 * * * *',
    '0 4 1 6 *': '0 4 1 6 *',
  }
  for (const [cron, text] of Object.entries(cases)) {
    expect(saySchedule(cron)).toBe(text)
    expect(writeSchedule(readSchedule(cron))).toBe(cron)
  }
})

it('dit une durée', () => {
  const at = (s: number) => new Date(s * 1000).toISOString()
  expect(lasted(at(0), at(12))).toBe('12 s')
  expect(lasted(at(0), at(245))).toBe('4 min')
  expect(lasted(at(0), at(7500))).toBe('2 h 05')
})
