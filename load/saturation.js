// L2: the traffic of L1, and every step brings a quarter more visitors. The runner looks for the
// highest step with a p95 up to 500 ms, up to 1 % errors, and all visitors served.
import exec from 'k6/execution'
import { Counter, Rate, Trend } from 'k6/metrics'
import { mixed, people, seconds, summaryTrendStats } from './shop.js'

export { handleSummary } from './shop.js'

const steps = []
const warmup = seconds('WARMUP')
const length = seconds('MEASURE') / seconds('STEPS')
for (let i = 0, rate = seconds('RATE'); i < seconds('STEPS'); i++, rate *= 1.25) {
  const name = `step_${Math.round(rate)}`
  steps.push({ rate: Math.round(rate), took: new Trend(`${name}_ms`), failed: new Rate(`${name}_failed`), visits: new Counter(`${name}_visits`) })
}

// A stage that is far beyond its limit needs no more visitors. The limit itself is at 500 ms.
const thresholds = {}
for (const step of steps) thresholds[`step_${step.rate}_ms`] = [{ threshold: 'p(95)<2000', abortOnFail: true }]

export const options = {
  summaryTrendStats,
  thresholds,
  scenarios: {
    visitors: {
      executor: 'ramping-arrival-rate',
      startRate: steps[0].rate,
      timeUnit: '1s',
      preAllocatedVUs: people,
      gracefulStop: '20s',
      stages: [
        { target: steps[0].rate, duration: `${warmup}s` },
        ...steps.flatMap(({ rate }) => [{ target: rate, duration: '0s' }, { target: rate, duration: `${length}s` }]),
      ],
    },
  },
}

export default function () {
  const since = (Date.now() - exec.scenario.startTime) / 1000 - warmup
  const step = steps[Math.floor(since / length)]
  const settled = step && since % length >= length / 5 // what the step before has left behind is not its fault
  if (settled) step.visits.add(1)
  mixed((_, took, failed) => {
    if (!settled) return
    step.took.add(took)
    step.failed.add(failed)
  })
}
