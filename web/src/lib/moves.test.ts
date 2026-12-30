import { expect, test } from 'vitest'
import type { View } from '../api/client'
import { movingOf, trialCommand } from './moves'

const service = (from: string, to: string, tried: boolean) => ({ from, to, try: tried })
const move = { services: [service('s1', 'k1', true), service('s2', 'k2', false), service('s3', 'k3', true)] }
const door = (service: string, port: number, open = false) => ({ service, port, host: '10.43.0.9', public: open })
const view = {
  moves: [move],
  doors: [door('k1', 80), door('k1', 443, true), door('k2', 5432), door('k3', 8080), door('autre', 90)],
} as unknown as View

test('la commande ne donne accès qu’aux services lancés, sans port en double', () => {
  expect(trialCommand(view, view.moves[0] as View['moves'][number])).toBe(
    'ssh -N -L 8080:10.43.0.9:80 -L 8081:10.43.0.9:8080 utilisateur@serveur',
  )
})

test('un service est reconnu des deux côtés de son passage', () => {
  expect(movingOf(view, { id: 's2' })).toBe(move)
  expect(movingOf(view, { id: 'k3' })).toBe(move)
  expect(movingOf(view, { id: 'autre' })).toBeUndefined()
})
