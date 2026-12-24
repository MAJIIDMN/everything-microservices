import type { Schemas } from '../api/client'

export function money({ amount_minor, currency }: Schemas['Money']) {
  const format = new Intl.NumberFormat('en-US', { style: 'currency', currency })
  return format.format(amount_minor / 10 ** (format.resolvedOptions().maximumFractionDigits ?? 2))
}

const dates = new Intl.DateTimeFormat('en-US', { dateStyle: 'medium' })
export const date = (time: string) => dates.format(new Date(time))

export function duration(seconds: number) {
  const minutes = Math.max(1, Math.round(seconds / 60))
  const hours = Math.floor(minutes / 60)
  if (hours === 0) return `${minutes} min`
  return minutes % 60 === 0 ? `${hours} h` : `${hours} h ${minutes % 60} min`
}

export const count = (number: number, one: string, many = `${one}s`) =>
  `${number} ${number === 1 ? one : many}`

export const rating = ({ average, count: reviews }: Schemas['Rating']) =>
  average === null || reviews === 0 ? 'No reviews yet' : `${average} of 5, ${count(reviews, 'review')}`

const levels: Record<string, string> = {
  beginner: 'Beginner',
  intermediate: 'Intermediate',
  advanced: 'Advanced',
}
/** A level that this version does not know is shown as it is. */
export const levelName = (level: string) => levels[level] ?? level
