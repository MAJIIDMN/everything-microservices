// What the visitors of a measurement do. The three scripts next to this file decide how many come.
import http from 'k6/http'
import { sleep } from 'k6'
import { SharedArray } from 'k6/data'
import exec from 'k6/execution'
import { Counter, Rate, Trend } from 'k6/metrics'

// The runner has signed these people in before, see README.md.
const tokens = new SharedArray('tokens', () => JSON.parse(open('/run/tokens.json')))
const courses = new SharedArray('courses', () => JSON.parse(open('/run/courses.json')))
export const people = tokens.length
export const seconds = (name) => Number(__ENV[name])

const flows = ['browse', 'recommendations', 'cart', 'checkout']
const metrics = {}
for (const flow of flows) {
  metrics[flow] = {
    took: new Trend(`${flow}_ms`),
    failed: new Rate(`${flow}_failed`),
    failedAt: new Trend(`${flow}_failed_at_s`), // seconds since the measurement began
  }
}
const completed = new Counter('orders_completed')
const unfinished = new Counter('orders_unfinished') // not completed within the time that somebody would wait
const completion = new Trend('completion_ms') // from the click on "pay" until the page shows the course

// The runner compares these lines with the database, also those of the warm-up. An order that was asked for and not
// accepted has no answer: k6 breaks off every visitor when a threshold ends the run.
const payment = (what, order) => console.log(`payment ${what} ${order}`)

const elapsed = () => (Date.now() - exec.scenario.startTime) / 1000

// A flow ends with the first request that fails, as a visitor would.
class Failed extends Error {}

function ask(flow, observe, method, path, expected, body, headers = {}) {
  const response = http.request(method, `${__ENV.BASE_URL}${path}`, body && JSON.stringify(body), {
    timeout: '5s',
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${tokens[(exec.vu.idInTest - 1) % tokens.length]}`,
      ...headers,
    },
  })
  const failed = !expected.includes(response.status)
  observe(flow, response.timings.duration, failed)
  if (failed) {
    if (Math.random() < 0.02) console.warn(`${method} ${path.replace(/[0-9a-f-]{36}/, 'ID')} ${response.status} ${String(response.body).slice(0, 150)}`)
    throw new Failed()
  }
  return response
}

// Counts nothing during the warm-up.
export function observe(flow, took, failed) {
  const since = elapsed() - seconds('WARMUP')
  if (since < 0) return
  metrics[flow].took.add(took)
  metrics[flow].failed.add(failed)
  if (failed) metrics[flow].failedAt.add(since)
}

// The same visitor does the same in every stage: chance comes from the number of the iteration.
function dice(salt) {
  let x = (exec.scenario.iterationInTest * 2654435761 + salt * 40503) >>> 0
  x = Math.imul(x ^ (x >>> 15), 2246822519)
  x = Math.imul(x ^ (x >>> 13), 3266489917)
  return ((x ^ (x >>> 16)) >>> 0) / 4294967296
}
const pick = (list, salt) => list[Math.floor(dice(salt) * list.length)]

const lists = ['', '?sort=rating', '?sort=price_asc', '?category=design', '?category=music&level=beginner', '?q=maps', '?q=python']

function browse(observe) {
  ask('browse', observe, 'GET', `/v1/courses${pick(lists, 1)}`, [200])
  const course = pick(courses, 2)
  ask('browse', observe, 'GET', `/v1/courses/${course.slug}`, [200])
  ask('browse', observe, 'GET', `/v1/courses/${course.id}/reviews`, [200])
  ask('recommendations', observe, 'GET', `/v1/recommendations?course_id=${course.id}`, [200])
}

const owned = (response) => response.status === 409 // they have it already, and the shop is right to refuse

function cart(observe) {
  const path = `/v1/cart/items/${pick(courses, 3).id}`
  if (owned(ask('cart', observe, 'PUT', path, [200, 409]))) return
  ask('cart', observe, 'GET', '/v1/cart', [200])
  ask('cart', observe, 'DELETE', path, [200])
}

export function checkout(observe) {
  let added
  for (let salt = 4; !added || owned(added); salt++) {
    added = ask('checkout', observe, 'PUT', `/v1/cart/items/${pick(courses, salt).id}`, [200, 409])
  }
  const order = ask('checkout', observe, 'POST', '/v1/orders', [201], { expected_total: added.json('total') }, { 'Idempotency-Key': crypto.randomUUID() })
  const id = order.json('id')
  const path = `/v1/orders/${id}`
  const clicked = Date.now()
  payment('asked', id)
  ask('checkout', observe, 'POST', `${path}/payment`, [202], { payment_token: 'tok_ok' })
  payment('accepted', id)
  while (Date.now() - clicked < 15000) {
    sleep(0.05)
    if (ask('checkout', observe, 'GET', path, [200]).json('status') === 'completed') {
      completed.add(1)
      if (elapsed() >= seconds('WARMUP')) completion.add(Date.now() - clicked)
      return
    }
  }
  unfinished.add(1)
}

// Runs a flow, and tells the runner when the measurement begins.
export function visit(flow, observer = observe) {
  if (exec.scenario.iterationInTest === 0) console.log('started')
  try {
    flow(observer)
  } catch (error) {
    if (!(error instanceof Failed)) throw error
  }
}

// 80 % browse, 15 % use the cart, 5 % buy, evenly mixed.
export function mixed(observer) {
  const place = (exec.scenario.iterationInTest * 7) % 20
  visit(place === 0 ? checkout : place < 4 ? cart : browse, observer)
}

export const summaryTrendStats = ['med', 'p(95)', 'p(99)', 'min', 'max', 'count']
export const handleSummary = (data) => ({ '/run/summary.json': JSON.stringify(data) })
