import { ApiError, api, unwrap } from './client'

export const passkeySupported = () =>
  typeof PublicKeyCredential !== 'undefined' && 'parseCreationOptionsFromJSON' in PublicKeyCredential

async function ask<T>(prompt: Promise<T | null>): Promise<T> {
  try {
    const got = await prompt
    if (got) return got
  } catch (e) {
    if (e instanceof DOMException && e.name === 'InvalidStateError')
      throw new ApiError(0, 'Cette passkey est déjà enregistrée.')
  }
  throw new ApiError(0, 'La demande de passkey a été annulée.')
}

export async function loginWithPasskey() {
  const { id, options } = await unwrap(api.POST('/api/login/passkey/start'))
  const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(options as PublicKeyCredentialRequestOptionsJSON)
  const credential = (await ask(navigator.credentials.get({ publicKey }))) as PublicKeyCredential
  await unwrap(api.POST('/api/login/passkey/finish', { body: { id, credential: credential.toJSON() } }))
}

export async function addPasskey(name: string) {
  const { id, options } = await unwrap(api.POST('/api/account/passkeys/start'))
  const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(options as PublicKeyCredentialCreationOptionsJSON)
  const credential = (await ask(navigator.credentials.create({ publicKey }))) as PublicKeyCredential
  await unwrap(api.POST('/api/account/passkeys/finish', { body: { id, name, credential: credential.toJSON() } }))
}
