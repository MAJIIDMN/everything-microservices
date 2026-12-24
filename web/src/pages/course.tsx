import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useParams } from 'react-router'
import type { Schemas } from '../api/client'
import { hasCode } from '../api/errors'
import { courseQuery, reviewsQuery } from '../api/queries'
import { Buy } from '../ui/buy'
import { Level, useCategoryName } from '../ui/course-list'
import { count, date, duration, money, rating } from '../ui/format'
import { Markdown } from '../ui/markdown'
import { NotFound } from '../ui/messages'
import { More } from '../ui/more'
import { Recommendations } from '../ui/recommendations'
import { Failure, Loading } from '../ui/states'
import { Strip } from '../ui/strip'
import { useTitle } from '../ui/title'

export function Course() {
  const { slug = '' } = useParams()
  const { data: course, error, refetch } = useQuery(courseQuery(slug))
  const categoryName = useCategoryName()
  useTitle(course?.title)

  if (hasCode(error, 'not_found')) return <NotFound />
  if (!course) {
    if (error) return <Failure what="The course did not load." error={error} onRetry={refetch} />
    return <Loading what="the course" lines={12} />
  }
  return (
    <>
      <div className="course">
        <header>
          <h1>{course.title}</h1>
          <p className="lead">{course.summary}</p>
          <ul className="facts">
            <li>
              <Level level={course.level} />
            </li>
            <li>
              {categoryName(course.category)} by {course.instructor_name}
            </li>
            <li>{rating(course.rating)}</li>
          </ul>
        </header>
        <aside className="buy" aria-label="Buy this course">
          <p className="price">{money(course.price)}</p>
          <Buy courseId={course.id} />
          <p className="soft">You can ask for your money back within 14 days.</p>
        </aside>
        <div className="about">
          <Markdown>{course.description}</Markdown>
          <Lessons lessons={course.lessons} />
          <Reviews courseId={course.id} />
        </div>
      </div>
      <Recommendations courseId={course.id} />
    </>
  )
}

function Lessons({ lessons }: { lessons: Schemas['LessonOutline'][] }) {
  const total = lessons.reduce((sum, lesson) => sum + lesson.duration_s, 0)
  return (
    <section>
      <h2 id="lessons">Lessons</h2>
      <p className="soft">
        {count(lessons.length, 'lesson')}, {duration(total)}
      </p>
      <Strip lessons={lessons} />
      <ol className="outline" aria-labelledby="lessons">
        {lessons.map((lesson) => (
          <li key={lesson.id}>
            <span>{lesson.title}</span>
            <span className="soft">{duration(lesson.duration_s)}</span>
          </li>
        ))}
      </ol>
    </section>
  )
}

function Reviews({ courseId }: { courseId: string }) {
  const list = useInfiniteQuery(reviewsQuery(courseId))
  const reviews = list.data?.pages.flatMap((page) => page.items)
  return (
    <section>
      <h2>Reviews</h2>
      {reviews ? (
        reviews.length > 0 ? (
          <ul className="reviews">
            {reviews.map((review) => (
              <li key={review.id}>
                <Review review={review} />
              </li>
            ))}
          </ul>
        ) : (
          <p>Nobody has reviewed this course yet. Learners who own it can.</p>
        )
      ) : list.error ? (
        <Failure what="The reviews did not load." error={list.error} onRetry={list.refetch} />
      ) : (
        <Loading what="reviews" />
      )}
      <More list={list}>Show more reviews</More>
    </section>
  )
}

export function Review({ review }: { review: Schemas['Review'] }) {
  return (
    <article className="review">
      <p>
        <strong>{review.rating} of 5</strong> from {review.author_name}
        <span className="soft">, {date(review.created_at)}</span>
      </p>
      <p className="written">{review.body}</p>
    </article>
  )
}
