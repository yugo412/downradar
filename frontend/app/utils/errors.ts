const DEFAULT_ERROR = 'Something went wrong. Please try again.'

// Backend errors are lower-case fragments written for a log, and a page reads
// them as a sentence: trimmed, with a capital first letter and a final mark.
export function errorSentence(message: string | null | undefined): string {
  const trimmed = (message ?? '').trim()
  if (!trimmed) return ''
  const sentence = trimmed.charAt(0).toUpperCase() + trimmed.slice(1)
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`
}

export function errorMessage(
  message: string | null | undefined,
  fallback = DEFAULT_ERROR,
): string {
  return errorSentence(message) || errorSentence(fallback)
}

export function apiError(err: unknown, fallback = DEFAULT_ERROR): string {
  const data = (err as { data?: { error?: string } })?.data
  return errorMessage(data?.error, fallback)
}
