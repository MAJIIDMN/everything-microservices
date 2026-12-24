/**
 * The lessons of a course in one line: a box for each lesson, as wide as the lesson is long, marked
 * when it is done. It repeats what the text next to it says, so screen readers skip it.
 */
export function Strip({ lessons }: { lessons: { id: string; duration_s: number; completed?: boolean }[] }) {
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
