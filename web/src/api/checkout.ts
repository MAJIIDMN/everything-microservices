import type { Schemas } from './client'

// The key of a checkout stays the same until the order exists or the cart changes. So a second try
// after a lost answer, or after a reload, finds the first order instead of making another one.

const name = 'checkout'

export function checkoutKey(cart: Schemas['Cart']): string {
  const contents = JSON.stringify([cart.items.map((item) => item.course.id).sort(), cart.total])
  const saved = JSON.parse(sessionStorage.getItem(name) ?? 'null') as { contents: string; key: string } | null
  if (saved?.contents === contents) return saved.key
  const key = crypto.randomUUID()
  sessionStorage.setItem(name, JSON.stringify({ contents, key }))
  return key
}

export const forgetCheckout = () => sessionStorage.removeItem(name)
