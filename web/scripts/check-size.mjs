// Fails when the browser has to load too much JavaScript, compressed: for the first page, or for all of
// them. Each page has a file of its own, so the first one needs a bit more than index.html names.
import { readdirSync, readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const size = (files) =>
  files.reduce((sum, file) => sum + gzipSync(readFileSync(`dist/assets/${file}`)).length, 0) / 1000
const named = [...readFileSync('dist/index.html', 'utf8').matchAll(/(?:src|href)="\/assets\/([^"]+\.js)"/g)]
if (named.length === 0) throw new Error('dist/index.html loads no script')
const all = readdirSync('dist/assets').filter((file) => file.endsWith('.js'))

for (const [what, files, limit] of [
  ['initial', named.map((match) => match[1]), 130],
  ['all', all, 200],
]) {
  console.log(`${what} JavaScript: ${size(files).toFixed(1)} KB of ${limit} KB, compressed with gzip`)
  if (size(files) > limit) process.exitCode = 1
}
