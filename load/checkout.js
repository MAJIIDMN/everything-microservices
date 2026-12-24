// L3: only purchases, at a fixed rate that every stage can hold. How long until the course is there?
import { checkout, people, seconds, summaryTrendStats, visit } from './shop.js'

export { handleSummary } from './shop.js'
export const options = {
  summaryTrendStats,
  scenarios: {
    buyers: {
      executor: 'constant-arrival-rate',
      rate: seconds('RATE'),
      timeUnit: '1s',
      duration: `${seconds('WARMUP') + seconds('MEASURE')}s`,
      preAllocatedVUs: people,
      gracefulStop: '20s',
    },
  },
}
export default () => visit(checkout)
