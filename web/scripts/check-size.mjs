// Fails when the browser has to load too much JavaScript, compressed. Each page has a file of its own and
// needs others. So it counts everything that a visit needs when it starts there, and then all files.
import { readdirSync, readFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'

const read = (file) => readFileSync(`dist/assets/${file}`)
const all = readdirSync('dist/assets').filter((file) => file.endsWith('.js'))
const start = [...readFileSync('dist/index.html', 'utf8').matchAll(/(?:src|href)="\/assets\/([^"]+\.js)"/g)]
if (start.length === 0) throw new Error('dist/index.html loads no script')

const needs = (file, found) => {
  if (found.has(file)) return
  found.add(file)
  // Only what is loaded together with it. `import("./x.js")` waits until somebody opens that page.
  for (const [, other] of read(file)
    .toString()
    .matchAll(/(?:from|import)\s*"\.\/([^"]+\.js)"/g))
    needs(other, found)
}
const size = (files) => files.reduce((sum, file) => sum + gzipSync(read(file)).length, 0) / 1000
const visit = (file) => {
  const found = new Set()
  for (const next of [...start.map((match) => match[1]), file]) needs(next, found)
  return size([...found])
}

const home = all.find((file) => file.startsWith('home-'))
if (!home) throw new Error('the first page has no file of its own')
const largest = all.reduce((most, file) => (visit(file) > visit(most) ? file : most))
for (const [what, kilobytes, limit] of [
  ['the first page', visit(home), 130],
  [`the largest page, ${largest}`, visit(largest), 165],
  ['all pages', size(all), 200],
]) {
  console.log(`JavaScript of ${what}: ${kilobytes.toFixed(1)} KB of ${limit} KB, compressed with gzip`)
  if (kilobytes > limit) process.exitCode = 1
}
