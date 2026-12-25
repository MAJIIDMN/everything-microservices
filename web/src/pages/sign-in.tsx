import { useMutation } from '@tanstack/react-query'
import { type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { api } from '../api/client'
import { ApiError, read } from '../api/errors'
import { shareSession, useSession } from '../api/session'
import { ActionButton, Problem } from '../ui/action-button'
import { explain } from '../ui/explain'
import { Redirect } from '../ui/redirect'
import { useTitle } from '../ui/title'

type Values = Record<string, string>

const rules: Record<string, (value: string) => string | undefined> = {
  display_name: (name) =>
    name.trim() === '' ? 'Enter your name.' : name.length > 80 ? 'Use at most 80 characters.' : undefined,
  email: (email) =>
    /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email) && email.length <= 254
      ? undefined
      : 'Enter an email address, such as you@example.com.',
  password: (password) => (password ? undefined : 'Enter your password.'),
}
const newPassword = (password: string) =>
  password.length < 12 || password.length > 128 ? 'Use at least 12 characters, and at most 128.' : undefined

/** Only an address of this shop, so that a link cannot send somebody elsewhere after the login. */
export function returnPath(next: string | null): string {
  if (!next?.startsWith('/') || !URL.canParse(next, location.origin)) return '/'
  const url = new URL(next, location.origin)
  // The path of "/.//evil.example" is "//evil.example", which is an address elsewhere again.
  return url.origin === location.origin && !url.pathname.startsWith('//') ? url.pathname + url.search : '/'
}

export function Login() {
  return (
    <SignIn
      title="Sign in"
      rules={{ email: rules.email, password: rules.password }}
      send={({ email = '', password = '' }) =>
        read(api.POST('/v1/auth/login', { body: { email, password } }))
      }
      problems={{ invalid_credentials: 'This email and password do not belong together.' }}
      other={{ to: '/register', text: 'Create an account' }}
    >
      {(errors) => (
        <>
          <Field label="Email" name="email" type="email" autoComplete="username" error={errors.email} />
          <Field
            label="Password"
            name="password"
            type="password"
            autoComplete="current-password"
            error={errors.password}
          />
        </>
      )}
    </SignIn>
  )
}

export function Register() {
  return (
    <SignIn
      title="Create account"
      rules={{ display_name: rules.display_name, email: rules.email, password: newPassword }}
      send={({ display_name = '', email = '', password = '' }) =>
        read(api.POST('/v1/auth/register', { body: { display_name, email, password, role: 'learner' } }))
      }
      problems={{}}
      other={{ to: '/login', text: 'Sign in to an account you have' }}
    >
      {(errors) => (
        <>
          <Field
            label="Name"
            hint="Shown next to your reviews."
            name="display_name"
            autoComplete="name"
            error={errors.display_name}
          />
          <Field label="Email" name="email" type="email" autoComplete="email" error={errors.email} />
          <Field
            label="Password"
            hint="At least 12 characters."
            name="password"
            type="password"
            autoComplete="new-password"
            error={errors.password}
          />
        </>
      )}
    </SignIn>
  )
}

function SignIn(props: {
  title: string
  rules: Record<string, ((value: string) => string | undefined) | undefined>
  send: (values: Values) => Promise<Parameters<typeof shareSession>[0]>
  problems: Record<string, string>
  other: { to: string; text: string }
  children: (errors: Values) => ReactNode
}) {
  useTitle(props.title)
  const session = useSession()
  const [params] = useSearchParams()
  const [errors, setErrors] = useState<Values>({})
  const form = useRef<HTMLFormElement>(null)
  const submit = useMutation({
    mutationFn: props.send,
    onSuccess: shareSession,
    onError: (error) => setErrors(fieldErrors(error, props.rules)),
  })
  useEffect(() => {
    if (Object.keys(errors).length > 0)
      form.current?.querySelector<HTMLElement>('[aria-invalid=true]')?.focus()
  }, [errors])

  // This also runs right after signing in.
  if (session) return <Redirect to={returnPath(params.get('next'))} />

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const values = Object.fromEntries(new FormData(event.currentTarget)) as Values
    const mistakes: Values = {}
    for (const [name, rule] of Object.entries(props.rules)) {
      const mistake = rule?.(values[name] ?? '')
      if (mistake) mistakes[name] = mistake
    }
    setErrors(mistakes)
    if (Object.keys(mistakes).length === 0) submit.mutate(values)
  }

  const failed = submit.error && Object.keys(errors).length === 0
  return (
    <form ref={form} className="sign-in" noValidate onSubmit={onSubmit}>
      <h1>{props.title}</h1>
      {props.children(errors)}
      <Problem>{failed ? explain(submit.error, props.problems) : undefined}</Problem>
      <ActionButton type="submit" pending={submit.isPending}>
        {props.title}
      </ActionButton>
      <Link to={{ pathname: props.other.to, search: params.toString() }}>{props.other.text}</Link>
    </form>
  )
}

/** What the server says about a field, in the words of the form. */
function fieldErrors(error: unknown, known: object): Values {
  if (!(error instanceof ApiError)) return {}
  if (error.code === 'email_taken') return { email: 'This email has an account already. Sign in instead.' }
  const texts: Values = {
    display_name: 'This name cannot be used.',
    email: 'Enter an email address, such as you@example.com.',
    password: 'This password cannot be used.',
  }
  return Object.fromEntries(
    error.fields
      .filter(({ field }) => field in known)
      .map(({ field }) => [field, texts[field] ?? 'Check this field.']),
  )
}

function Field(props: {
  label: string
  hint?: string
  name: string
  type?: string
  autoComplete: string
  error: string | undefined
}) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{props.label}</label>
      {props.hint && !props.error && (
        <p id={`${id}-text`} className="soft">
          {props.hint}
        </p>
      )}
      {props.error && (
        <p id={`${id}-text`} className="trouble">
          {props.error}
        </p>
      )}
      <input
        id={id}
        name={props.name}
        type={props.type ?? 'text'}
        autoComplete={props.autoComplete}
        aria-invalid={props.error ? true : undefined}
        aria-describedby={props.error || props.hint ? `${id}-text` : undefined}
      />
    </div>
  )
}
