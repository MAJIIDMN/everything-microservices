import type { Schemas } from '../api/client'
import { count } from './format'

type Lesson = { id: string; duration_s: number; completed?: boolean }

/**
 * The lessons of a course in one line: a box for each lesson, marked when it is done. With the
 * lessons at hand a box is as wide as its lesson is long. It repeats what the text next to it says,
 * so screen readers skip it.
 */
export function Strip(props: { lessons: Lesson[] } | { done: number; total: number }) {
  const lessons: Lesson[] =
    'lessons' in props
      ? props.lessons
      : Array.from({ length: props.total }, (_, index) => ({
          id: String(index),
          duration_s: 60,
          completed: index < props.done,
        }))
  return (
    <span className="strip" aria-hidden="true">
      {lessons.map((lesson) => (
        <i
          key={lesson.id}
          className={lesson.completed ? 'done' : undefined}
          style={{ flexGrow: Math.max(lesson.duration_s, 60) }}
        />
      ))}
    </span>
  )
}

export const progressText = ({ completed_lessons, total_lessons }: Schemas['Progress']) =>
  `${completed_lessons} of ${count(total_lessons, 'lesson')} done`
