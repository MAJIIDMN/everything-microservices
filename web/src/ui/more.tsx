import { passFocusOn } from './focus'

/** Loads the next page of a list. */
export function More({
  list,
  children,
}: {
  list: {
    hasNextPage: boolean
    isFetchingNextPage: boolean
    isFetchNextPageError: boolean
    fetchNextPage: () => void
  }
  children: string
}) {
  if (!list.hasNextPage) return null
  return (
    <div className="more">
      <button ref={passFocusOn} type="button" className="button quiet" onClick={() => list.fetchNextPage()}>
        {list.isFetchingNextPage ? 'Loading more' : children}
      </button>
      {list.isFetchNextPageError && (
        <p className="trouble" role="alert">
          The next part did not load.
        </p>
      )}
    </div>
  )
}
