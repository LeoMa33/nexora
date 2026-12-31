// Un programme écrit souvent ses messages ordinaires sur la sortie d'erreur :
// le niveau se lit donc dans la ligne elle-même.
const BAD = /\b(error|err|fatal|panic|critical|crit|emerg|exception|failed|failure|erreur|échec)\b/i
const WARN = /\b(warn|warning|deprecated|alerte|attention)\b/i
const CODE = /" ([1-5]\d\d) \d+/
const NONE = /\b(0|no|without) (errors?|failures?|failed|warnings?)\b|\b(errors?|failed|warnings?)[=:] ?0\b/gi

export function levelOf(text: string): 'error' | 'warn' | '' {
  const code = Number(CODE.exec(text)?.[1])
  if (code) return code >= 500 ? 'error' : code >= 400 ? 'warn' : ''
  const line = text.replace(NONE, '')
  return BAD.test(line) ? 'error' : WARN.test(line) ? 'warn' : ''
}
