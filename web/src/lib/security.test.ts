import { describe, expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { findings } from './security'

const service = (more: Partial<Service>): Service =>
  ({
    id: 'x',
    name: 'site_web',
    shortName: 'web',
    stack: 'site',
    orchestrator: 'swarm',
    mode: 'replicated',
    image: 'nginx:1.29',
    env: [],
    ports: [],
    mounts: [],
    networks: [],
    secrets: [],
    configs: [],
    constraints: [],
    limits: { cpus: 1, memoryBytes: 1e8 },
    desired: 1,
    hardened: true,
    privileged: false,
    ...more,
  }) as unknown as Service
const view = (...services: Service[]) => ({ services, networks: [], nodes: [], orchestrators: [] }) as unknown as View
const ids = (s: Service, scans: never[] = []) => findings(view(s), scans).map((x) => x.id)

describe('conseils sur les services en place', () => {
  it('signale un conteneur qui a tous les droits', () => {
    expect(ids(service({ privileged: true }))).toContain('privilegie')
    expect(ids(service({}))).not.toContain('privilegie')
  })
  it('ne propose le blocage des droits qu’aux services sans', () => {
    expect(ids(service({}))).not.toContain('droits')
    expect(ids(service({ hardened: false }))).toContain('droits')
  })
  it('met les failles critiques en tête', () => {
    const scans = [{ image: 'nginx:1.29', services: ['site_web'], state: 'done', result: { critical: 2 } }] as never[]
    const list = findings(view(service({ hardened: false })), scans)
    expect(list[0]).toMatchObject({ id: 'failles', tone: 'bad', key: 'site_web|failles' })
  })
  it('laisse de côté les tâches et Nexora', () => {
    expect(ids(service({ mode: 'replicated-job', privileged: true }))).toEqual([])
  })
})
