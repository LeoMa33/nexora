import { describe, expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { layout, VISITORS } from './layout'

const service = (id: string, stack: string, more: Partial<Service> = {}): Service => ({
  id,
  name: `${stack}_${id}`,
  shortName: id,
  stack,
  orchestrator: 'swarm',
  image: `${id}:1`,
  digest: '',
  mode: 'replicated',
  desired: 1,
  running: 1,
  state: 'ok',
  issue: '',
  ports: [],
  networks: [],
  mounts: [],
  env: [],
  secrets: [],
  configs: [],
  limits: { cpus: 0, memoryBytes: 0 },
  constraints: [],
  tasks: [],
  createdAt: '',
  updatedAt: '',
  ...more,
})
const port = (n: number) => ({ target: n, published: n, protocol: 'tcp', mode: 'ingress' })
const link = (from: string, to: string) => ({ from, to, port: 0, via: '' })
const view = (services: Service[], links: View['links'] = []): View => ({
  ready: true,
  online: true,
  seenAt: '',
  problem: '',
  orchestrators: [],
  nodes: [],
  services,
  networks: [],
  volumes: [],
  secrets: [],
  configs: [],
  links,
  containers: [],
  agents: [],
})

describe('layout', () => {
  it('accepte une infrastructure vide', () => {
    expect(layout(view([])).nodes).toEqual([])
  })

  it('place l’appelant à gauche de l’appelé et isole le proxy', () => {
    const l = layout(
      view(
        [service('proxy', 'npm', { ports: [port(443)] }), service('web', 'a'), service('db', 'a')],
        [link('web', 'db')],
      ),
    )
    const at = (id: string) => l.nodes.find((n) => n.id === id)
    expect(at('proxy')?.hub).toBe(true)
    expect(at(VISITORS)?.x).toBeLessThan(at('proxy')?.x ?? 0)
    expect(at('web')?.x).toBeLessThan(at('db')?.x ?? 0)
    expect(l.boxes.map((b) => b.stack)).toEqual(['a'])
  })

  it('termine sur une boucle de liens', () => {
    const l = layout(
      view([service('a', 's'), service('b', 's'), service('c', 's')], [link('a', 'b'), link('b', 'c'), link('c', 'a')]),
    )
    expect(new Set(l.nodes.map((n) => `${n.x},${n.y}`)).size).toBe(3)
  })

  it('ne superpose jamais deux services ni deux stacks', () => {
    const services = Array.from({ length: 60 }, (_, i) =>
      service(`s${i}`, `stack${i % 13}`, i % 7 ? {} : { ports: [port(8000 + i)] }),
    )
    const links = Array.from({ length: 50 }, (_, i) => link(`s${i}`, `s${(i * 7 + 13) % 60}`))
    const l = layout(view(services, links))
    expect(l.nodes.length).toBe(61)
    for (const [i, a] of l.nodes.entries())
      for (const b of l.nodes.slice(i + 1)) expect(Math.abs(a.x - b.x) > 90 || Math.abs(a.y - b.y) > 90).toBe(true)
    for (const [i, a] of l.boxes.entries())
      for (const b of l.boxes.slice(i + 1))
        expect(a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y).toBe(true)
    for (const e of l.edges) expect(e.d).not.toContain('NaN')
  })
})
