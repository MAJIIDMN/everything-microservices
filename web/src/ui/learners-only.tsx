import { useQuery } from '@tanstack/react-query'
import { Outlet, useLocation } from 'react-router'
import { refreshQuery } from '../api/queries'
import { useSession } from '../api/session'
import { Redirect } from './redirect'
import { Failure, Loading } from './states'

export const loginPath = (location: { pathname: string; search: string }) =>
  `/login?next=${encodeURIComponent(location.pathname + location.search)}`

/** Private pages. Without a session it opens the login, which leads back here. */
export function LearnersOnly() {
  const session = useSession()
  const location = useLocation()
  const { error, refetch } = useQuery(refreshQuery)
  if (session) return <Outlet />
  if (session === null) return <Redirect to={loginPath(location)} />
  if (error)
    return <Failure what="We could not check whether you are signed in." error={error} onRetry={refetch} />
  return <Loading what="your account" />
}
