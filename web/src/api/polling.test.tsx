import { QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { newQueryClient } from '../app'
import { order } from '../test/data'
import { useNow, useWatchedOrder } from './polling'
import { orderQuery } from './queries'

beforeEach(() => {
  vi.useFakeTimers()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

// The page renders every second. Timers of a busy browser fire late, so a render can fall into the
// last milliseconds before a poll is due. It must not start the wait again.
test.each([200, 490, 495, 500, 505, 700])(
  'a payment that starts %i ms after a render is asked for within a second',
  async (after) => {
    const processing = order({ payment: { id: 'p2', status: 'processing', failure_code: null } })
    const asked: number[] = []
    const client = newQueryClient()
    const { queryKey } = orderQuery('o1')
    client.setQueryData(queryKey, order())
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    )
    vi.stubGlobal('fetch', async () => {
      asked.push(Date.now())
      return Response.json(processing)
    })
    renderHook(
      () => {
        useNow()
        return useWatchedOrder('o1')
      },
      { wrapper },
    )
    await act(() => vi.advanceTimersByTimeAsync(1000 + after))
    const plain = window.setInterval
    vi.stubGlobal('setInterval', (run: () => void, wait: number) => plain(run, wait + 8))
    const started = Date.now()
    act(() => {
      client.setQueryData(queryKey, processing)
    })
    for (let ms = 0; ms < 1100; ms++) await act(() => vi.advanceTimersByTimeAsync(1))
    expect((asked[0] ?? Number.POSITIVE_INFINITY) - started).toBeLessThan(1000)
  },
)
