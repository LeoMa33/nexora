import { useMutation } from '@tanstack/react-query'
import { type ReactNode, useState } from 'react'
import { ApiError, api, messageOf, unwrap } from '../api/client'
import { Failure, Field } from './parts'

/**
 * Une action qui demande de confirmer son identité quand la dernière
 * vérification est ancienne. `identity` est à placer en bas du formulaire.
 */
export function useSensitive({ action, onDone }: { action: () => Promise<unknown>; onDone: () => void }) {
  const [asking, setAsking] = useState(false)
  const [password, setPassword] = useState('')
  const [digits, setDigits] = useState('')
  const run = useMutation({
    mutationFn: async () => {
      if (asking) {
        await unwrap(api.POST('/api/account/confirm', { body: { password, digits } }))
        setAsking(false)
      }
      await action()
    },
    onSuccess: onDone,
    onError: (e) => {
      if (e instanceof ApiError && e.status === 403) setAsking(true)
    },
  })
  const asked = run.error instanceof ApiError && run.error.status === 403
  const identity: ReactNode = (
    <>
      {asking && (
        <>
          <p>Votre dernière vérification date de plus de 10 minutes. Confirmez votre identité pour continuer.</p>
          <Field
            label="Mot de passe de Nexora"
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          <Field
            label="Code à 6 chiffres"
            inputMode="numeric"
            autoComplete="one-time-code"
            required
            value={digits}
            onChange={(e) => setDigits(e.target.value)}
          />
        </>
      )}
      <Failure>{run.isError && !asked && messageOf(run.error)}</Failure>
    </>
  )
  return { submit: () => run.mutate(), pending: run.isPending, identity }
}
