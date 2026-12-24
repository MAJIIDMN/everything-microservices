import { useQuery } from '@tanstack/react-query'
import { useRecommendationsQuery } from '../api/queries'
import { CourseList } from './course-list'

/** A page is complete without it, so it stays away while it loads, when it is empty and when it fails. */
export function Recommendations({ courseId }: { courseId?: string }) {
  const { data } = useQuery(useRecommendationsQuery(courseId))
  if (!data || data.items.length === 0) return null
  const together = courseId ? 'Often bought together' : 'Goes with your courses'
  return (
    <section className="block">
      <h2>{data.strategy === 'bought_together' ? together : 'Popular courses'}</h2>
      <CourseList courses={data.items} />
    </section>
  )
}
