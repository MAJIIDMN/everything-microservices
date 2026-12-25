import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { api, type Schemas } from '../api/client'
import { hasCode, isNowhere, read } from '../api/errors'
import { invalidate, ownedCourseQuery } from '../api/queries'
import { ActionButton, Problem } from '../ui/action-button'
import { explain } from '../ui/explain'
import { duration } from '../ui/format'
import { Markdown } from '../ui/markdown'
import { NotFound } from '../ui/messages'
import { Review } from '../ui/review'
import { Empty, Failure, Loading } from '../ui/states'
import { progressText, Strip } from '../ui/strip'
import { useTitle } from '../ui/title'

type OwnedCourse = Schemas['OwnedCourse']
type Lesson = Schemas['OwnedLesson']

export function Learn() {
  const { courseId = '' } = useParams()
  const { data: course, error, refetch } = useQuery(ownedCourseQuery(courseId))
  useTitle(course?.title)
  if (isNowhere(error)) return <NotFound />
  if (!course) {
    if (error) return <Failure what="The course did not load." error={error} onRetry={refetch} />
    return <Loading what="the course" lines={15} />
  }
  return <Contents key={course.course_id} course={course} />
}

function Contents({ course }: { course: OwnedCourse }) {
  const [params] = useSearchParams()
  // Chosen once: the page must not jump ahead when a lesson is marked.
  const [start] = useState(
    () => (course.lessons.find((lesson) => !lesson.completed) ?? course.lessons[0])?.id,
  )
  const position = (id: string | null | undefined) => course.lessons.findIndex((lesson) => lesson.id === id)
  const chosen = position(params.get('lesson'))
  const index = chosen >= 0 ? chosen : position(start)
  const lesson = course.lessons[index]
  const isFinished = course.lessons.length > 0 && course.lessons.every((one) => one.completed)
  return (
    <>
      <h1>{course.title}</h1>
      <div className="learn">
        <nav aria-label="Lessons">
          <Strip lessons={course.lessons} />
          <p role="status">
            {progressText(course.progress)}
            {isFinished && '. You have finished this course.'}
          </p>
          <ol className="outline">
            {course.lessons.map((one) => (
              <li key={one.id}>
                <Link
                  to={{ search: `lesson=${encodeURIComponent(one.id)}` }}
                  aria-current={one === lesson || undefined}
                >
                  <span className={one.completed ? 'marked' : undefined}>{one.title}</span>
                  {one.completed && <span className="hidden">, done</span>}
                </Link>
                <span className="soft">{duration(one.duration_s)}</span>
              </li>
            ))}
          </ol>
        </nav>
        <div className="about">
          {lesson ? (
            <LessonText key={lesson.id} course={course} lesson={lesson} next={course.lessons[index + 1]} />
          ) : (
            <Empty>This course has no lessons at the moment.</Empty>
          )}
          <OwnReview course={course} />
        </div>
      </div>
    </>
  )
}

function LessonText({
  course,
  lesson,
  next,
}: {
  course: OwnedCourse
  lesson: Lesson
  next: Lesson | undefined
}) {
  const client = useQueryClient()
  const heading = useRef<HTMLHeadingElement>(null)
  const [params] = useSearchParams()
  const wasChosen = params.get('lesson') === lesson.id
  // A chosen lesson starts at its heading, for the eye and for screen readers.
  useEffect(() => {
    if (wasChosen) heading.current?.focus()
  }, [wasChosen])

  const mark = useMutation({
    mutationFn: (completed: boolean) => {
      const params = { path: { course_id: course.course_id, lesson_id: lesson.id } }
      const address = '/v1/library/{course_id}/lessons/{lesson_id}/completion'
      return read(completed ? api.PUT(address, { params }) : api.DELETE(address, { params }))
    },
    onSuccess: (progress, completed) => {
      client.setQueryData(ownedCourseQuery(course.course_id).queryKey, (before) => {
        if (!before) return before
        const lessons = before.lessons.map((one) => (one.id === lesson.id ? { ...one, completed } : one))
        return { ...before, progress, lessons }
      })
      invalidate(client, ['getLibrary'])
    },
  })
  return (
    <article className="lesson">
      <h2 ref={heading} tabIndex={-1}>
        {lesson.title}
      </h2>
      <Markdown>{lesson.body}</Markdown>
      <div className="more">
        <ActionButton
          className={lesson.completed ? 'button quiet' : 'button'}
          pending={mark.isPending}
          onClick={() => mark.mutate(!lesson.completed)}
        >
          {lesson.completed ? 'Mark as not done' : 'Mark as done'}
        </ActionButton>
        {next && <Link to={{ search: `lesson=${encodeURIComponent(next.id)}` }}>Next: {next.title}</Link>}
        {!next && lesson.completed && <Link to="/library">Back to your library</Link>}
      </div>
      <Problem>{mark.error ? explain(mark.error) : undefined}</Problem>
    </article>
  )
}

function OwnReview({ course }: { course: OwnedCourse }) {
  const client = useQueryClient()
  const id = useId()
  const [mistake, setMistake] = useState<string>()
  const { queryKey } = ownedCourseQuery(course.course_id)
  const publish = useMutation({
    mutationFn: (body: Schemas['ReviewRequest']) =>
      read(
        api.POST('/v1/courses/{course_id}/reviews', {
          params: { path: { course_id: course.course_id } },
          body,
        }),
      ),
    onSuccess: (own_review) => {
      client.setQueryData(queryKey, (before) => before && { ...before, own_review })
      invalidate(client, ['listReviews', 'getCourse', 'listCourses'])
    },
    throwOnError: (error) => hasCode(error, 'forbidden'),
    onError: (error) =>
      hasCode(error, 'already_reviewed')
        ? client.invalidateQueries({ queryKey })
        : setMistake(explain(error)),
  })
  if (course.own_review) {
    return (
      <section tabIndex={-1}>
        <h2>Your review</h2>
        <Review review={course.own_review} />
      </section>
    )
  }

  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const rating = Number(form.get('rating'))
    const body = String(form.get('body')).trim()
    const isComplete = rating > 0 && body !== ''
    setMistake(isComplete ? undefined : 'Choose a rating and write a few words.')
    if (isComplete) publish.mutate({ rating, body })
  }
  return (
    <section tabIndex={-1}>
      <h2>Review this course</h2>
      <form className="review-form" noValidate onSubmit={onSubmit}>
        <fieldset className="stars">
          <legend>Rating, from 1 (poor) to 5 (excellent)</legend>
          {[1, 2, 3, 4, 5].map((rating) => (
            <label key={rating}>
              <input type="radio" name="rating" value={rating} />
              {rating}
            </label>
          ))}
        </fieldset>
        <div className="field">
          <label htmlFor={id}>Your review</label>
          <textarea id={id} name="body" rows={4} maxLength={2000} />
        </div>
        <div role="alert" aria-label="Review" className="trouble">
          {mistake}
        </div>
        <ActionButton type="submit" pending={publish.isPending}>
          Publish review
        </ActionButton>
      </form>
    </section>
  )
}
