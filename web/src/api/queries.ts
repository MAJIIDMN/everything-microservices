import { infiniteQueryOptions, type QueryClient, queryOptions } from '@tanstack/react-query'
import { api } from './client'
import { read } from './errors'
import type { operations } from './schema'
import { onSession, renew, useSession } from './session'

// The key of a query starts with the id of its operation in the contract.

export type CourseFilters = Omit<
  NonNullable<operations['listCourses']['parameters']['query']>,
  'cursor' | 'limit'
>

/** Asks once per page load whether the refresh cookie still belongs to a session. */
export const refreshQuery = queryOptions({
  queryKey: ['refresh'],
  queryFn: () => renew().then(() => true),
  staleTime: Number.POSITIVE_INFINITY,
})

export const categoriesQuery = queryOptions({
  queryKey: ['listCategories'],
  queryFn: ({ signal }) => read(api.GET('/v1/categories', { signal })),
  staleTime: Number.POSITIVE_INFINITY,
})

const paged = {
  initialPageParam: undefined as string | undefined,
  getNextPageParam: (page: { next_cursor: string | null }) => page.next_cursor ?? undefined,
}

export const coursesQuery = (filters: CourseFilters) =>
  infiniteQueryOptions({
    ...paged,
    queryKey: ['listCourses', filters],
    queryFn: ({ signal, pageParam }) =>
      read(api.GET('/v1/courses', { signal, params: { query: { ...filters, cursor: pageParam } } })),
  })

export const courseQuery = (slug: string) =>
  queryOptions({
    queryKey: ['getCourse', slug],
    queryFn: ({ signal }) => read(api.GET('/v1/courses/{slug}', { signal, params: { path: { slug } } })),
  })

export const reviewsQuery = (course_id: string) =>
  infiniteQueryOptions({
    ...paged,
    queryKey: ['listReviews', course_id],
    queryFn: ({ signal, pageParam }) =>
      read(
        api.GET('/v1/courses/{course_id}/reviews', {
          signal,
          params: { path: { course_id }, query: { cursor: pageParam } },
        }),
      ),
  })

/** They differ for each learner, so they wait until it is known who is asking. */
export function useRecommendationsQuery(course_id?: string) {
  const session = useSession()
  return queryOptions({
    queryKey: ['getRecommendations', course_id ?? null, session?.user.id ?? null],
    queryFn: ({ signal }) =>
      read(api.GET('/v1/recommendations', { signal, params: { query: { course_id } } })),
    enabled: session !== undefined,
  })
}

export const cartQuery = queryOptions({
  queryKey: ['getCart'],
  queryFn: ({ signal }) => read(api.GET('/v1/cart', { signal })),
})

export const orderQuery = (order_id: string) =>
  queryOptions({
    queryKey: ['getOrder', order_id],
    queryFn: ({ signal }) =>
      read(api.GET('/v1/orders/{order_id}', { signal, params: { path: { order_id } } })),
  })

export const ordersQuery = infiniteQueryOptions({
  ...paged,
  queryKey: ['listOrders'],
  queryFn: ({ signal, pageParam }) =>
    read(api.GET('/v1/orders', { signal, params: { query: { cursor: pageParam } } })),
})

export const libraryQuery = infiniteQueryOptions({
  ...paged,
  queryKey: ['getLibrary'],
  queryFn: ({ signal, pageParam }) =>
    read(api.GET('/v1/library', { signal, params: { query: { cursor: pageParam, limit: 50 } } })),
})

export const ownedCourseQuery = (course_id: string) =>
  queryOptions({
    queryKey: ['getOwnedCourse', course_id],
    queryFn: ({ signal }) =>
      read(api.GET('/v1/library/{course_id}', { signal, params: { path: { course_id } } })),
  })

export const invalidate = (client: QueryClient, operations: string[]) =>
  Promise.all(operations.map((operation) => client.invalidateQueries({ queryKey: [operation] })))

const everybodySeesTheSame = ['refresh', 'listCategories', 'listCourses', 'getCourse', 'listReviews']

/** Forgets what belongs to a learner as soon as somebody else, or nobody, is signed in. */
export function forgetOnUserChange(client: QueryClient, getUserId: () => string | undefined) {
  let userId = getUserId()
  return onSession(() => {
    if (getUserId() === userId) return
    userId = getUserId()
    client.removeQueries({ predicate: (query) => !everybodySeesTheSame.includes(String(query.queryKey[0])) })
  })
}
