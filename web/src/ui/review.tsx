import type { Schemas } from '../api/client'
import { date } from './format'

export function Review({ review }: { review: Schemas['Review'] }) {
  return (
    <article className="review">
      <p>
        <strong>{review.rating} of 5</strong> from {review.author_name}
        <span className="soft">, {date(review.created_at)}</span>
      </p>
      <p className="written">{review.body}</p>
    </article>
  )
}
