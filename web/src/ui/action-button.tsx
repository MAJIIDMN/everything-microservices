import type { ComponentProps } from 'react'
import { passFocusOn } from './focus'
import { useOnline } from './online'

/** A button that writes something. It does nothing offline, and nothing while the last click is on its way. */
export function ActionButton({
  pending,
  onClick,
  ...props
}: ComponentProps<'button'> & { pending: boolean }) {
  const online = useOnline()
  return (
    <button
      ref={passFocusOn}
      type="button"
      className="button"
      {...props}
      disabled={!online}
      aria-disabled={pending}
      onClick={(event) => {
        if (pending) event.preventDefault()
        else onClick?.(event)
      }}
    />
  )
}

/** Room for one message below a button. It is always there, so that screen readers notice the text. */
export const Problem = ({ children }: { children: string | undefined }) => (
  <div role="alert" className="trouble">
    {children}
  </div>
)
