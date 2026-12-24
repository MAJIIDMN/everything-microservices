import { useInfiniteQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { libraryQuery } from '../api/queries'
import { learnPath } from '../ui/buy'
import { More } from '../ui/more'
import { Empty, Failure, Loading } from '../ui/states'
import { progressText, Strip } from '../ui/strip'
import { useTitle } from '../ui/title'

export function Library() {
  useTitle('Library')
  const list = useInfiniteQuery(libraryQuery)
  const items = list.data?.pages.flatMap((page) => page.items)
  return (
    <>
      <h1>Library</h1>
      {items ? (
        items.length > 0 ? (
          <ul className="library">
            {items.map((item) => (
              <li key={item.course_id}>
                <h2>
                  <Link to={learnPath(item.course_id)}>{item.title}</Link>
                </h2>
                <Strip done={item.progress.completed_lessons} total={item.progress.total_lessons} />
                <p className="soft">{progressText(item.progress)}</p>
              </li>
            ))}
          </ul>
        ) : (
          <Empty
            action={
              <Link className="button" to="/courses">
                Browse courses
              </Link>
            }
          >
            You do not own a course yet.
          </Empty>
        )
      ) : list.error ? (
        <Failure what="Your library did not load." error={list.error} onRetry={list.refetch} />
      ) : (
        <Loading what="your library" lines={9} />
      )}
      <More list={list}>Show more of your courses</More>
    </>
  )
}
