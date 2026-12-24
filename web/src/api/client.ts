import createClient from 'openapi-fetch'
import type { components, paths } from './schema'
import { sessionFetch } from './session'

export type Schemas = components['schemas']

export const api = createClient<paths>({ baseUrl: location.origin, fetch: sessionFetch })
