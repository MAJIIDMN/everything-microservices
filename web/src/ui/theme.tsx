import { useSyncExternalStore } from 'react'

const system = window.matchMedia('(prefers-color-scheme: dark)')
const changed = new EventTarget()

const systemTheme = () => (system.matches ? 'dark' : 'light')
const currentTheme = () => document.documentElement.dataset.theme ?? systemTheme()

function subscribe(listener: () => void) {
  system.addEventListener('change', listener)
  changed.addEventListener('change', listener)
  return () => {
    system.removeEventListener('change', listener)
    changed.removeEventListener('change', listener)
  }
}

/** Without a choice the page follows the system. Going back to the theme of the system removes the choice. */
function choose(theme: string) {
  const root = document.documentElement
  if (theme === systemTheme()) delete root.dataset.theme
  else root.dataset.theme = theme
  try {
    if (root.dataset.theme) localStorage.setItem('theme', theme)
    else localStorage.removeItem('theme')
  } catch {
    // Without storage the choice lasts until the page is closed.
  }
  changed.dispatchEvent(new Event('change'))
}

export function ThemeSwitch() {
  const other = useSyncExternalStore(subscribe, currentTheme) === 'dark' ? 'light' : 'dark'
  return (
    <button type="button" className="link" onClick={() => choose(other)}>
      {other === 'dark' ? 'Dark' : 'Light'} <span className="wide-only">theme</span>
    </button>
  )
}
