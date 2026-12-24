import ReactMarkdown, { type Components } from 'react-markdown'

// The page has its own title, so headings of a text start below it.
const components: Components = {
  h1: 'h3',
  h2: 'h3',
  h3: 'h4',
  a: ({ href, children }) => (
    <a href={href} rel="noreferrer nofollow">
      {children}
    </a>
  ),
}

/** Text of an instructor. HTML in it is shown as text, and images are left out: they would tell another
 * server who reads this. */
export const Markdown = ({ children }: { children: string }) => (
  <div className="prose">
    <ReactMarkdown components={components} disallowedElements={['img']}>
      {children}
    </ReactMarkdown>
  </div>
)
