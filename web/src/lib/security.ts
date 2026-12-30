import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { Service, View } from '../api/client'
import { api, unwrap } from '../api/client'
import type { components } from '../api/schema'
import { type Advice, adviceFor, type Draft, emptyDraft, type Form, toForm } from './draft'
import { plural } from './format'
import { isKube, isOwn, spaceOf } from './infra'

type Status = components['schemas']['Status']
export type Finding = Advice & { service: Service; key: string }

/** Un service en place, vu comme un formulaire : assez pour les conseils, pas pour le modifier. */
export function formOf(s: Service): Form {
  const kube = isKube(s)
  const base = emptyDraft()
  return {
    ...toForm({
      ...base,
      orchestrator: s.orchestrator,
      name: s.shortName,
      stack: kube ? spaceOf(s) : s.stack,
      mode: s.mode as Form['mode'],
      replicas: s.desired,
      image: s.image,
      env: s.env,
      // Un port réservé au serveur n'est pas ouvert.
      ports: s.ports.map((p) => ({ ...p, published: p.local ? 0 : p.published }) as Draft['ports'][number]),
      mounts: s.mounts,
      networks: s.networks,
      limits: s.limits,
      fine: { ...base.fine, noNewPrivileges: s.hardened },
      version: 1,
      ...(s.orchestrator === 'compose' && { file: { path: '', fixedImage: false, kept: [] } }),
    }),
    privileged: s.privileged,
  }
}

export const keyOf = (s: Service, a: Pick<Advice, 'id'>) => `${s.name}|${a.id}`

/** Les conseils pour tous les services en place. */
export function findings(view: View, scans: Status[]): Finding[] {
  const order = { bad: 0, warn: 1, info: 2 }
  const flawed = new Map(scans.flatMap((x) => x.services.map((name) => [name, x] as const)))
  return view.services
    .filter((s) => !isOwn(s) && s.mode !== 'pod' && !s.mode.endsWith('-job'))
    .flatMap((s) => {
      const list = adviceFor(formOf(s), view)
      const scan = flawed.get(s.name)?.result
      if (scan?.critical)
        list.push({
          id: 'failles',
          tone: 'bad',
          title: `${plural(scan.critical, 'faille critique', 'failles critiques')} dans son image`,
          text: 'Une version plus récente en corrige souvent la plupart. Le détail est dans la partie Versions de sa fiche.',
        })
      return list.map((a) => ({ ...a, service: s, key: keyOf(s, a) }))
    })
    .sort((a, b) => order[a.tone] - order[b.tone])
}

export function useIgnored() {
  const queries = useQueryClient()
  const list = useQuery({
    queryKey: ['ignored'],
    staleTime: 60_000,
    queryFn: () => unwrap(api.GET('/api/advice/ignored')),
  })
  const set = useMutation({
    mutationFn: (x: { service: string; advice: string; ignored: boolean }) =>
      unwrap(api.PUT('/api/advice/ignored', { body: x })),
    onSettled: () => queries.invalidateQueries({ queryKey: ['ignored'] }),
  })
  return { list: list.data ?? [], ready: list.isSuccess, set }
}
