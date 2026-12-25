import '@testing-library/jest-dom/vitest'
import { locks } from 'node:worker_threads'
import { cleanup, configure } from '@testing-library/react'
import { afterAll, afterEach, beforeAll } from 'vitest'
import { server } from './server'

// On a busy computer the first page takes longer than the usual second.
configure({ asyncUtilTimeout: 10_000 })

// jsdom has no Web Locks. Node has the same interface.
Object.defineProperty(navigator, 'locks', { value: locks })
window.scrollTo = () => {}

beforeAll(() => server.listen({ onUnhandledFrame: 'error' }))
afterEach(() => {
  cleanup()
  server.resetHandlers()
  sessionStorage.clear()
  localStorage.clear()
})
afterAll(() => server.close())

// jsdom has no media queries: the system asks for the light theme.
window.matchMedia = (media) =>
  Object.assign(new EventTarget(), { media, matches: false }) as unknown as MediaQueryList
