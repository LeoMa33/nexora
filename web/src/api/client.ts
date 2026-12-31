import createClient from 'openapi-fetch'
import type { components, paths } from './schema'

export type Schemas = components['schemas']
export type View = Schemas['View']
export type Service = Schemas['Service']
export type ServiceTask = Schemas['ServiceTask']
export type Node = Schemas['Node']
export type Metrics = Schemas['Metrics']
export type Usage = Schemas['Usage']
export type Point = Schemas['Point']
export type Traffic = Schemas['Live']
export type LinkUsage = Schemas['LinkUsage']
export type Request = Schemas['Request']
export type LinkWork = Schemas['LinkWork']
export type LogLine = { at: string; stream: string; taskId: string; text: string }

export const api = createClient<paths>({ baseUrl: '/', credentials: 'same-origin' })

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

type Result<T> = { data?: T; error?: unknown; response: Response }

/** Renvoie la donnée, ou lève une erreur dont le message peut être affiché. */
export async function unwrap<T>(call: Promise<Result<T>>): Promise<T> {
  let res: Result<T>
  try {
    res = await call
  } catch {
    throw new ApiError(0, 'Nexora ne répond pas. Vérifiez que la passerelle est ouverte.')
  }
  if (!res.response.ok) {
    const detail = (res.error as { detail?: string } | undefined)?.detail
    throw new ApiError(res.response.status, detail ?? 'La demande a échoué. Réessayez.')
  }
  return res.data as T
}

export const messageOf = (e: unknown) => (e instanceof Error ? e.message : 'La demande a échoué. Réessayez.')
