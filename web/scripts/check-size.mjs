// Fails when the JavaScript that the first page loads is larger than the limit, compressed.
import { readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const limit = 200_000
const page = readFileSync('dist/index.html', 'utf8')
const files = [...page.matchAll(/(?:src|href)="(\/[^"]+\.js)"/g)].map((match) => match[1])
if (!files.some((file) => file.startsWith('/assets/'))) throw new Error('dist/index.html loads no script')
const size = files.reduce((sum, file) => sum + gzipSync(readFileSync(`dist${file}`)).length, 0)
console.log(`initial JavaScript: ${(size / 1000).toFixed(1)} KB of ${limit / 1000} KB, compressed with gzip`)
if (size > limit) process.exit(1)
