import { describe, expect, it } from 'vitest'
import type { Service, Traffic, View } from '../api/client'
import { callersNow, callsOf, covers, letIn, readOutlet, readPorts } from './guard'

const service = (id: string, name: string, more: Partial<Service> = {}) =>
  ({
    id,
    name,
    orchestrator: 'kubernetes',
    ports: [],
    exposes: [],
    calls: [],
    image: '',
    ...more,
  }) as unknown as Service

describe('readOutlet', () => {
  it.each([
    ['api.exemple.com', { host: 'api.exemple.com', port: 0 }],
    [' API.exemple.com:8443 ', { host: 'api.exemple.com', port: 8443 }],
    ['https://api.exemple.com/v1?x=1', { host: 'api.exemple.com', port: 443 }],
    ['http://api.exemple.com', { host: 'api.exemple.com', port: 80 }],
    ['203.0.113.4:25', { host: '203.0.113.4', port: 25 }],
    ['2001:db8::1', { host: '2001:db8::1', port: 0 }],
    ['[2001:db8::1]:443', { host: '2001:db8::1', port: 443 }],
  ])('lit %s', (text, want) => expect(readOutlet(text)).toEqual(want))
  it.each(['', 'exemple', 'a b.com', 'x.com:99999'])('refuse « %s »', (t) => expect(readOutlet(t)).toBeUndefined())
})

it('readPorts lit une liste', () => {
  expect(readPorts('80, 443 80')).toEqual([80, 443])
  expect(readPorts('')).toEqual([])
  expect(readPorts('80, x')).toBeUndefined()
})

it('covers : sans port, tous sont permis', () => {
  expect(covers([{ host: 'a.b', port: 0 }], { host: 'a.b', port: 443 })).toBe(true)
  expect(covers([{ host: 'a.b', port: 80 }], { host: 'a.b', port: 443 })).toBe(false)
})

const live = (links: object[]) => ({ on: true, links }) as unknown as Traffic

it('callsOf réunit variables et trafic', () => {
  const s = service('a', 's/a', { calls: [{ host: 'x.fr', port: 443 }] })
  const out = callsOf(
    s,
    live([
      { from: 'a', to: '', host: 'x.fr', port: 443 },
      { from: 'a', to: '', host: 'y.fr', port: 25 },
      { from: 'b', to: '', host: 'z.fr', port: 25 },
    ]),
  )
  expect(out).toEqual([
    { host: 'x.fr', port: 443, seen: true },
    { host: 'y.fr', port: 25, seen: true },
  ])
})

describe('appelants', () => {
  const api = service('api', 's/api')
  const view = {
    services: [service('web', 's/web'), service('npm', 'npm', { orchestrator: 'swarm' }), api],
    links: [
      { from: 'web', to: 'api', port: 80 },
      { from: 'npm', to: 'api', port: 80 },
    ],
    doors: [{ service: 'api', port: 80, target: 8080 }],
  } as unknown as View
  it('reprend ceux qui appellent déjà, sur le port du conteneur', () =>
    expect(callersNow(view, api, null)).toEqual([
      { service: '', ports: [8080] },
      { service: 's/web', ports: [8080] },
    ]))
  it('permet un appel refusé sans oublier les autres', () => {
    const to = { ...api, callers: { only: true, problem: '', list: [{ service: 's/web', ports: [9000] }] } } as Service
    expect(letIn(view, to, view.services[0] as Service, 80)).toEqual([{ service: 's/web', ports: [9000, 8080] }])
    expect(letIn(view, to, view.services[1] as Service, 80)).toEqual([
      { service: 's/web', ports: [9000] },
      { service: '', ports: [8080] },
    ])
  })
})
