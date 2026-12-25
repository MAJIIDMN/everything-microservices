import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { type CourseFilters, categoriesQuery, coursesQuery } from '../api/queries'
import { CourseList } from '../ui/course-list'
import { passFocusOn } from '../ui/focus'
import { count, levelName } from '../ui/format'
import { More } from '../ui/more'
import { Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

const levels = ['beginner', 'intermediate', 'advanced'] as const
const sorts = {
  relevance: 'Best match',
  newest: 'Newest',
  rating: 'Best rated',
  price_asc: 'Lowest price',
  price_desc: 'Highest price',
}
const prices = [2500, 5000, 10000]

/** The address holds the filters under the names of the contract. What the contract refuses is left out. */
export function filtersFrom(params: URLSearchParams): CourseFilters {
  const q = params.get('q')?.trim().slice(0, 100) || undefined
  const price = params.get('max_price_minor')
  const sort = params.get('sort')
  return {
    q,
    category: params.get('category') || undefined,
    level: levels.find((level) => level === params.get('level')),
    max_price_minor: price && /^\d{1,9}$/.test(price) ? Number(price) : undefined,
    sort: sort && Object.hasOwn(sorts, sort) ? (sort as keyof typeof sorts) : q ? 'relevance' : undefined,
  }
}

export function Courses() {
  const [params, setParams] = useSearchParams()
  const filters = filtersFrom(params)
  const categories = useQuery(categoriesQuery)
  const title = filters.q ? `Courses about “${filters.q}”` : 'Courses'
  useTitle(title)

  const change = (name: string) => (value: string) =>
    setParams((before) => {
      const after = new URLSearchParams(before)
      if (value) after.set(name, value)
      else after.delete(name)
      return after
    })

  return (
    <>
      <h1>{title}</h1>
      <form className="filters" aria-label="Filters" onSubmit={(event) => event.preventDefault()}>
        <Choice label="Category" value={filters.category} onChange={change('category')}>
          <option value="">All categories</option>
          {categories.data?.items.map((category) => (
            <option key={category.slug} value={category.slug}>
              {category.name}
            </option>
          ))}
        </Choice>
        <Choice label="Level" value={filters.level} onChange={change('level')}>
          <option value="">All levels</option>
          {levels.map((level) => (
            <option key={level} value={level}>
              {levelName(level)}
            </option>
          ))}
        </Choice>
        <Choice
          label="Price"
          value={filters.max_price_minor?.toString()}
          onChange={change('max_price_minor')}
        >
          <option value="">Any price</option>
          {prices.map((price) => (
            <option key={price} value={price}>
              Up to ${price / 100}
            </option>
          ))}
        </Choice>
        <Choice label="Sort by" value={filters.sort ?? 'newest'} onChange={change('sort')}>
          {Object.entries(sorts).map(([value, name]) => (
            <option key={value} value={value} disabled={value === 'relevance' && !filters.q}>
              {name}
            </option>
          ))}
        </Choice>
      </form>
      <Results filters={filters} />
    </>
  )
}

function Choice(props: {
  label: string
  value: string | undefined
  onChange: (value: string) => void
  children: ReactNode
}) {
  return (
    <label>
      <span>{props.label}</span>
      <select value={props.value ?? ''} onChange={(event) => props.onChange(event.target.value)}>
        {props.children}
      </select>
    </label>
  )
}

function Results({ filters }: { filters: CourseFilters }) {
  const list = useInfiniteQuery({ ...coursesQuery(filters), placeholderData: keepPreviousData })
  const courses = list.data?.pages.flatMap((page) => page.items)
  return (
    <div aria-busy={list.isPlaceholderData}>
      {/* Always there, so that a screen reader hears what a filter has changed. */}
      <div role="status">
        {courses?.length === 0 && <p className="notice">No course matches this search.</p>}
        {courses && courses.length > 0 && (
          <p className="soft">
            {list.hasNextPage
              ? `The first ${count(courses.length, 'course')}`
              : count(courses.length, 'course')}
          </p>
        )}
      </div>
      {courses ? (
        courses.length > 0 ? (
          <>
            <h2 className="hidden">Results</h2>
            <CourseList courses={courses} />
            <More list={list}>Show more courses</More>
          </>
        ) : (
          <p ref={passFocusOn} className="more">
            <Link className="button quiet" to="/courses">
              Show all courses
            </Link>
          </p>
        )
      ) : list.error ? (
        <Failure what="The courses did not load." error={list.error} onRetry={list.refetch} />
      ) : (
        <Loading what="courses" lines={18} />
      )}
    </div>
  )
}
