/** Dit si une image est celle d'un registre, et non d'un outil autour. */
export function isRegistry(image: string): boolean {
  const parts = image
    .replace(/@.*/, '')
    .replace(/:[^:/]*$/, '')
    .split('/')
  if (parts.length > 1 && /[.:]|^localhost$/.test(parts[0] ?? '')) parts.shift()
  return ['registry', 'library/registry', 'distribution/distribution'].includes(parts.join('/'))
}
