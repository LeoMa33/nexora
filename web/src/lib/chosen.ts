import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, api, unwrap } from '../api/client'

/** Les logos choisis à la main, par nom de service. */
export const useLogos = () =>
  useQuery({
    queryKey: ['logos'],
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: () => unwrap(api.GET('/api/logos')),
  })

const SIDE = 160

/** Redessine l'image choisie : le fichier d'origine, qui peut contenir du code, ne part jamais. */
async function redraw(file: File): Promise<string> {
  if (file.size > 2 ** 20) throw new ApiError(0, 'Ce fichier dépasse 1 Mio.')
  const url = URL.createObjectURL(file)
  try {
    const image = new Image()
    image.src = url
    await image.decode()
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = SIDE
    const k = SIDE / Math.max(image.naturalWidth || 1, image.naturalHeight || 1)
    const [w, h] = [(image.naturalWidth || 1) * k, (image.naturalHeight || 1) * k]
    canvas.getContext('2d')?.drawImage(image, (SIDE - w) / 2, (SIDE - h) / 2, w, h)
    for (const quality of [0.92, 0.75, 0.5]) {
      const out = canvas.toDataURL('image/webp', quality)
      if (out.length <= 60_000) return out
    }
  } catch {
    throw new ApiError(0, 'Cette image ne peut pas être lue. Essayez un autre fichier SVG ou PNG.')
  } finally {
    URL.revokeObjectURL(url)
  }
  throw new ApiError(0, 'Cette image est trop détaillée. Essayez-en une plus simple.')
}

/** Choisit un logo, ou remet celui d'origine sans fichier. */
export function useChooseLogo(name: string) {
  const queries = useQueryClient()
  const params = { path: { name } }
  return useMutation({
    mutationFn: async (file: File | undefined) => {
      if (file) await unwrap(api.PUT('/api/logos/{name}', { params, body: { image: await redraw(file) } }))
      else await unwrap(api.DELETE('/api/logos/{name}', { params }))
    },
    onSuccess: () => queries.invalidateQueries({ queryKey: ['logos'] }),
  })
}
