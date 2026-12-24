import { useContext, useLayoutEffect } from 'react'
import { UNSAFE_DataRouterContext, useLocation, useNavigate } from 'react-router'

/**
 * Like <Navigate replace>, but it never undoes what the learner has done in the meantime.
 *
 * The router knows of a click at once, and the page a moment later. In between, this page is still
 * shown although the learner has left it. Only the router itself can tell, and there is no safer
 * name for it.
 */
export function Redirect({ to }: { to: string }) {
  const router = useContext(UNSAFE_DataRouterContext)?.router
  const { key } = useLocation()
  const navigate = useNavigate()
  // Before the browser shows the page, so that nobody can click on it first.
  useLayoutEffect(() => {
    if (router?.state.location.key === key) navigate(to, { replace: true })
  }, [router, key, navigate, to])
  return null
}
