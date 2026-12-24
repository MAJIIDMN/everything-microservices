import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useLocation } from 'react-router'
import { forgetCheckout } from '../api/checkout'
import { api } from '../api/client'
import { read } from '../api/errors'
import { cartQuery, libraryQuery } from '../api/queries'
import { useSession } from '../api/session'
import { ActionButton, Problem } from './action-button'
import { explain } from './explain'
import { loginPath } from './learners-only'

export const learnPath = (courseId: string) => `/learn/${encodeURIComponent(courseId)}`

/** The next step for this course: sign in, add it, go to the cart, or open it. */
export function Buy({ courseId }: { courseId: string }) {
  const session = useSession()
  const location = useLocation()
  const client = useQueryClient()
  const cart = useQuery({ ...cartQuery, enabled: Boolean(session) })
  // shortcut: this knows the 50 newest courses of a learner. For older ones the server says
  // already_enrolled. Ask for the single course once learners own more.
  const library = useInfiniteQuery({ ...libraryQuery, enabled: Boolean(session) })
  const add = useMutation({
    mutationFn: () =>
      read(api.PUT('/v1/cart/items/{course_id}', { params: { path: { course_id: courseId } } })),
    onSuccess: (cart) => {
      forgetCheckout()
      client.setQueryData(cartQuery.queryKey, cart)
    },
  })

  if (session === undefined) return null
  if (session === null) {
    return (
      <Link className="button" to={loginPath(location)}>
        Sign in to buy
      </Link>
    )
  }
  if (library.data?.pages.some((page) => page.items.some((item) => item.course_id === courseId))) {
    return (
      <Link className="button" to={learnPath(courseId)}>
        Open the course
      </Link>
    )
  }
  if (cart.data?.items.some((item) => item.course.id === courseId)) {
    return (
      <Link className="button" to="/cart">
        Go to your cart
      </Link>
    )
  }
  return (
    <>
      <ActionButton pending={add.isPending} onClick={() => add.mutate()}>
        Add to cart
      </ActionButton>
      <Problem>
        {add.error
          ? explain(add.error, {
              already_enrolled: 'This course is in your library already.',
              cart_full: 'Your cart is full. Check out first, or remove a course.',
              course_unavailable: 'This course is no longer for sale.',
              not_found: 'This course is no longer for sale.',
            })
          : undefined}
      </Problem>
    </>
  )
}
