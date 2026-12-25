import { useSyncExternalStore } from 'react'
import type { Schemas } from './client'
import { ApiError } from './errors'

// The access token lives in memory only. The refresh token is a cookie that scripts cannot read. It
// works once: a second use ends the session, so all tabs of a browser have to take turns. They do it
// with a lock, and the tab that refreshed gives the result to the others.

type Session = Schemas['Session']

const channel = new BroadcastChannel('session')
const listeners = new Set<() => void>()
let session: Session | null | undefined // undefined until the first answer
let expiresAt = 0
let renewal: Promise<void> | undefined

function setSession(next: typeof session) {
  session = next
  expiresAt = next ? Date.now() + next.expires_in * 1000 : 0
  for (const listener of listeners) listener()
}

channel.onmessage = (event: MessageEvent<typeof session>) => setSession(event.data)

/** Takes over a session, or its end, in this tab and in all others. */
export function shareSession(next: typeof session) {
  setSession(next)
  channel.postMessage(next)
}

export const getSession = () => session

export function onSession(listener: () => void) {
  listeners.add(listener)
  return () => {
    listeners.delete(listener)
  }
}

/** null for a guest, undefined while nobody knows yet. */
export const useSession = () => useSyncExternalStore(onSession, getSession)

/** Swaps the refresh cookie for a new session. Calls that overlap share one request. */
export function renew(): Promise<void> {
  renewal ??= takeTurns().finally(() => {
    renewal = undefined
  })
  return renewal
}

async function takeTurns() {
  const wasFree = await navigator.locks.request('refresh', { ifAvailable: true }, async (lock) => {
    if (lock) await refresh()
    return lock !== null
  })
  if (wasFree) return
  let shared = false
  const stop = onSession(() => {
    shared = true
  })
  await navigator.locks.request('refresh', async () => {
    // The other tab sent its result before it let go of the lock. It may still be on its way.
    for (let waited = 0; !shared && waited < 500; waited += 20) {
      await new Promise((done) => setTimeout(done, 20))
    }
    stop()
    if (!shared) await refresh() // the other tab failed
  })
}

async function refresh() {
  // keepalive: the new cookie has to arrive even when the page is closed now.
  const response = await fetch(new URL('/v1/auth/refresh', location.origin), {
    method: 'POST',
    keepalive: true,
  })
  if (response.ok) shareSession(await response.json())
  else if (response.status === 401) shareSession(null)
  else
    throw new ApiError({
      code: 'internal_error',
      status: response.status,
      ...(await response.json().catch(() => ({}))),
    })
}

/** fetch with the access token. After a 401 it refreshes once and repeats the request. */
export async function sessionFetch(request: Request): Promise<Response> {
  if (new URL(request.url).pathname.startsWith('/v1/auth/')) return fetch(request)
  if (session && Date.now() >= expiresAt) await renew()
  const sentWith = session?.access_token
  const sentBy = session?.user.id
  const again = request.clone()
  const response = await fetch(withToken(request))
  if (response.status !== 401 || !sentWith) return response
  if (session?.access_token === sentWith) await renew()
  // Somebody else may have signed in meanwhile, and what the first one clicked is not theirs to do.
  return session?.user.id === sentBy ? fetch(withToken(again)) : response
}

function withToken(request: Request) {
  if (session) request.headers.set('Authorization', `Bearer ${session.access_token}`)
  return request
}
