// L1, and the traffic behind L4, L5 and L6: visitors come at a fixed rate, however slow the shop is.
import { mixed, people, seconds, summaryTrendStats } from './shop.js'

export { handleSummary } from './shop.js'
export const options = {
  summaryTrendStats,
  scenarios: {
    visitors: {
      executor: 'constant-arrival-rate',
      rate: seconds('RATE'),
      timeUnit: '1s',
      duration: `${seconds('WARMUP') + seconds('MEASURE')}s`,
      preAllocatedVUs: people,
      gracefulStop: '20s',
    },
  },
}
export default () => mixed()
