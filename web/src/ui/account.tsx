import { useMutation, useQuery } from '@tanstack/react-query'
import { type MouseEvent, useId } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { api } from '../api/client'
import { read } from '../api/errors'
import { cartQuery } from '../api/queries'
import { shareSession, useSession } from '../api/session'
import { ActionButton, Problem } from './action-button'
import { explain } from './explain'
import { count } from './format'
import { loginPath } from './learners-only'

export function Account() {
  const session = useSession()
  const location = useLocation()
  if (session === undefined) return null
  if (session) return <Menu name={session.user.display_name} email={session.user.email} />
  const isSignIn = ['/login', '/register'].includes(location.pathname)
  return <Link to={isSignIn ? `/login${location.search}` : loginPath(location)}>Sign in</Link>
}

function Menu({ name, email }: { name: string; email: string }) {
  const id = useId()
  const navigate = useNavigate()
  const { data: cart } = useQuery(cartQuery)
  const signOut = useMutation({
    mutationFn: () => read(api.POST('/v1/auth/logout')),
    // Leave first: a private page without a session would open the login.
    onSuccess: async () => {
      await navigate('/', { flushSync: true })
      shareSession(null)
    },
  })
  const close = (event: MouseEvent<HTMLElement>) =>
    event.currentTarget.closest<HTMLElement>('[popover]')?.hidePopover?.()
  const items = cart?.items.length ?? 0
  return (
    <>
      <Link to="/cart">
        Cart
        {items > 0 && (
          <>
            <span className="badge" aria-hidden="true">
              {items}
            </span>
            <span className="hidden">, {count(items, 'course')}</span>
          </>
        )}
      </Link>
      <button type="button" className="link" popoverTarget={id}>
        Account
      </button>
      <div id={id} popover="auto" className="menu">
        <p>
          <strong>{name}</strong>
          <span className="soft">{email}</span>
        </p>
        <Link to="/library" onClick={close}>
          Library
        </Link>
        <Link to="/orders" onClick={close}>
          Orders
        </Link>
        <ActionButton className="link" pending={signOut.isPending} onClick={() => signOut.mutate()}>
          Sign out
        </ActionButton>
        <Problem>{signOut.error ? explain(signOut.error) : undefined}</Problem>
      </div>
    </>
  )
}
