import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { categoriesQuery, coursesQuery } from '../api/queries'
import { CourseList } from '../ui/course-list'
import { Recommendations } from '../ui/recommendations'
import { Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

export function Home() {
  useTitle(undefined)
  return (
    <>
      <section className="opening">
        <div>
          <h1>Written courses you can finish in an evening</h1>
          <p>
            No videos. Each course is a handful of short lessons with something to try, and you keep it for as
            long as you like.
          </p>
          <Link className="button" to="/courses">
            Browse all courses
          </Link>
        </div>
        <Categories />
      </section>
      <NewCourses />
      <Recommendations />
    </>
  )
}

function Categories() {
  const { data, error, refetch } = useQuery(categoriesQuery)
  if (error) return <Failure what="The categories did not load." error={error} onRetry={refetch} />
  if (!data) return <Loading what="categories" lines={6} />
  return (
    <nav aria-label="Categories">
      <ul className="categories">
        {data.items.map((category) => (
          <li key={category.slug}>
            <Link to={`/courses?category=${encodeURIComponent(category.slug)}`}>{category.name}</Link>
          </li>
        ))}
      </ul>
    </nav>
  )
}

function NewCourses() {
  const { data, error, refetch } = useInfiniteQuery(coursesQuery({}))
  const courses = data?.pages[0]?.items.slice(0, 4)
  return (
    <section className="block">
      <h2>New courses</h2>
      {courses ? (
        courses.length > 0 ? (
          <CourseList courses={courses} />
        ) : (
          <p>There is no course for sale yet.</p>
        )
      ) : error ? (
        <Failure what="The new courses did not load." error={error} onRetry={refetch} />
      ) : (
        <Loading what="new courses" lines={9} />
      )}
    </section>
  )
}
