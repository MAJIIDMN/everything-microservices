import { type QueryClient, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { checkoutKey, forgetCheckout } from '../api/checkout'
import { api, type Schemas } from '../api/client'
import { hasCode, read } from '../api/errors'
import { cartQuery, invalidate, orderQuery } from '../api/queries'
import { ActionButton, Problem } from '../ui/action-button'
import { explain } from '../ui/explain'
import { money } from '../ui/format'
import { Empty, Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

export function Cart() {
  useTitle('Your cart')
  const { data: cart, error, refetch } = useQuery(cartQuery)
  return (
    <>
      <h1>Your cart</h1>
      {cart ? (
        cart.items.length > 0 ? (
          <Contents cart={cart} />
        ) : (
          <Empty
            action={
              <Link className="button" to="/courses">
                Browse courses
              </Link>
            }
          >
            Your cart is empty.
          </Empty>
        )
      ) : error ? (
        <Failure what="Your cart did not load." error={error} onRetry={refetch} />
      ) : (
        <Loading what="your cart" lines={6} />
      )}
    </>
  )
}

const removeItem = (course_id: string) =>
  read(api.DELETE('/v1/cart/items/{course_id}', { params: { path: { course_id } } }))

function Contents({ cart }: { cart: Schemas['Cart'] }) {
  const client = useQueryClient()
  const navigate = useNavigate()
  const [problem, setProblem] = useState<string>()

  const remove = useMutation({
    mutationFn: removeItem,
    onMutate: () => setProblem(undefined),
    onSuccess: (cart) => {
      forgetCheckout()
      client.setQueryData(cartQuery.queryKey, cart)
    },
    onError: (error) => setProblem(explain(error)),
  })

  const checkOut = useMutation({
    mutationFn: () =>
      read(
        api.POST('/v1/orders', {
          params: { header: { 'Idempotency-Key': checkoutKey(cart) } },
          body: { expected_total: cart.total },
        }),
      ),
    onMutate: () => setProblem(undefined),
    onSuccess: async (order) => {
      forgetCheckout()
      client.setQueryData(orderQuery(order.id).queryKey, order)
      await navigate(`/orders/${order.id}/pay`)
      invalidate(client, ['getCart', 'listOrders'])
    },
    onError: async (error) => setProblem(await react(client, error)),
  })

  return (
    <div className="cart" tabIndex={-1}>
      <ul className="lines">
        {cart.items.map(({ course, available }) => (
          <li key={course.id}>
            <Link to={`/courses/${course.slug}`}>{course.title}</Link>
            <span className="price">{available ? money(course.price) : 'No longer for sale'}</span>
            <ActionButton
              className="link"
              pending={remove.isPending}
              aria-label={`Remove ${course.title}`}
              onClick={() => remove.mutate(course.id)}
            >
              Remove
            </ActionButton>
          </li>
        ))}
      </ul>
      <div className="total">
        <p>
          Total <strong className="price">{money(cart.total)}</strong>
        </p>
        <ActionButton pending={checkOut.isPending} onClick={() => checkOut.mutate()}>
          Check out
        </ActionButton>
        <Problem>{problem}</Problem>
        <p className="soft">You choose a card on the next page.</p>
      </div>
    </div>
  )
}

/** Does what the error table of the contract asks for, and says it. */
async function react(client: QueryClient, error: unknown): Promise<string> {
  const loadCart = () => client.fetchQuery({ ...cartQuery, staleTime: 0 })
  try {
    if (hasCode(error, 'price_changed')) {
      return `A price has changed. The total is now ${money((await loadCart()).total)}. Check out again if you agree.`
    }
    if (hasCode(error, 'course_unavailable')) {
      const gone = (await loadCart()).items.filter((item) => !item.available).map((item) => item.course)
      for (const course of gone) client.setQueryData(cartQuery.queryKey, await removeItem(course.id))
      forgetCheckout()
      const names = gone.map((course) => course.title).join(' and ')
      return `${names || 'A course'} ${gone.length > 1 ? 'are' : 'is'} no longer for sale, so we took ${gone.length > 1 ? 'them' : 'it'} out of your cart.`
    }
    if (hasCode(error, 'cart_empty')) await loadCart()
  } catch (failure) {
    return explain(failure)
  }
  if (hasCode(error, 'idempotency_key_reused')) forgetCheckout()
  return explain(error, {
    already_enrolled: 'You own a course in this cart already. Remove it, you find it in your library.',
    idempotency_key_reused: 'This checkout got mixed up with another one. Check out again.',
    cart_empty: 'Your cart is empty.',
  })
}
