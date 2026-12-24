import { onlineManager } from '@tanstack/react-query'
import { useEffect, useRef, useSyncExternalStore } from 'react'
import { Link, Outlet, ScrollRestoration, useLocation } from 'react-router'
import { ThemeSwitch } from './theme'

export const useOnline = () =>
  useSyncExternalStore(
    (listener) => onlineManager.subscribe(listener),
    () => onlineManager.isOnline(),
  )

export function Layout() {
  const online = useOnline()
  const main = useMainFocus()
  return (
    <>
      <a className="skip button" href="#main">
        Skip to content
      </a>
      <div role="status">
        {!online && (
          <p className="offline">You are offline. You can read what is open, but not buy or save.</p>
        )}
      </div>
      <header className="top">
        <Link className="wordmark" to="/">
          <span>Syllabus</span>
        </Link>
        <nav aria-label="Main">
          <ThemeSwitch />
        </nav>
      </header>
      <main id="main" ref={main} tabIndex={-1}>
        <Outlet />
      </main>
      <footer className="bottom">
        <p>A demo shop. The payment provider is a fake one and moves no money.</p>
        <a href="/openapi.yaml">API contract</a>
      </footer>
      <ScrollRestoration />
    </>
  )
}

/** After a change of page the focus moves to the content, as it would after a real page load. */
function useMainFocus() {
  const main = useRef<HTMLElement>(null)
  const { pathname } = useLocation()
  const shown = useRef(pathname)
  useEffect(() => {
    if (shown.current !== pathname) main.current?.focus({ preventScroll: true })
    shown.current = pathname
  }, [pathname])
  return main
}
