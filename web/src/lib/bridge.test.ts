import { describe, expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { addressesOf, kubeName } from '../pages/bridge'

const service = (id: string, name: string, orchestrator: string) => ({ id, name, orchestrator }) as Service
const app = service('k1', 'vitrine/app', 'kubernetes')
const cache = service('k2', 'vitrine/cache', 'kubernetes')
const other = service('k3', 'mesures/tableau', 'kubernetes')
const base = service('d1', 'nuage_db', 'swarm')
const view = {
  joined: true,
  doors: [{ service: 'k2', name: 'cache.vitrine', host: '10.43.0.9', port: 6379, target: 6379, public: false }],
  passages: [{ id: 'vitrine/base', space: 'vitrine', name: 'base', to: 'd1', target: 5432 }],
} as unknown as View

describe('passage entre orchestrateurs', () => {
  it('donne le nom court dans le même espace, complet ailleurs, et l’adresse fixe à Docker', () => {
    expect(addressesOf(view, app, cache)).toEqual(['cache:6379'])
    expect(addressesOf(view, other, cache)).toEqual(['cache.vitrine:6379'])
    expect(addressesOf(view, base, cache)).toEqual(['10.43.0.9:6379'])
    expect(addressesOf({ ...view, joined: false }, base, cache)).toEqual([])
  })
  it('ne propose un passage qu’à son espace', () => {
    expect(addressesOf(view, app, base)).toEqual(['base:5432'])
    expect(addressesOf(view, other, base)).toEqual([])
  })
  it('propose un nom accepté par Kubernetes', () => {
    expect(kubeName('Nuage_DB')).toBe('nuage-db')
    expect(kubeName('2_base-')).toBe('base')
    expect(kubeName('42')).toBe('service')
  })
})
