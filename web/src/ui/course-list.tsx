import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import { Link } from 'react-router'
import type { Schemas } from '../api/client'
import { categoriesQuery } from '../api/queries'
import { levelName, money, rating } from './format'

export function useCategoryName() {
  const { data } = useQuery(categoriesQuery)
  return (slug: string) => data?.items.find((category) => category.slug === slug)?.name ?? slug
}

export function CourseList({ courses }: { courses: Schemas['CourseCard'][] }) {
  return (
    <ul className="courses">
      {courses.map((course) => (
        <li key={course.id}>
          <CourseRow course={course} />
        </li>
      ))}
    </ul>
  )
}

function CourseRow({ course }: { course: Schemas['CourseCard'] }) {
  const title = useId()
  const categoryName = useCategoryName()
  return (
    <article className="course-row" aria-labelledby={title}>
      <h3 id={title}>
        <Link to={`/courses/${course.slug}`}>{course.title}</Link>
      </h3>
      <p className="summary">{course.summary}</p>
      <p className="price">{money(course.price)}</p>
      <ul className="facts">
        <li>
          <Level level={course.level} />
        </li>
        <li>
          {categoryName(course.category)} by {course.instructor_name}
        </li>
        <li>{rating(course.rating)}</li>
      </ul>
    </article>
  )
}

/** One, two or three bars, so that levels can be compared down a list. */
export function Level({ level }: { level: string }) {
  const bars = ['beginner', 'intermediate', 'advanced'].indexOf(level) + 1
  return (
    <span className="level">
      {bars > 0 && (
        <span aria-hidden="true" className="bars">
          <i className={bars > 0 ? 'on' : undefined} />
          <i className={bars > 1 ? 'on' : undefined} />
          <i className={bars > 2 ? 'on' : undefined} />
        </span>
      )}
      <span>{levelName(level)}</span>
    </span>
  )
}
