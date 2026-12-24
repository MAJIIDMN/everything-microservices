import { draft, expect, type Schemas, test, uniqueWord } from './shop'

type Course = Schemas['InstructorCourse']

test('J7 an instructor writes, publishes and withdraws a course', async ({ person, request }) => {
  const [instructor, owner, late] = [
    await person('Noor', 'instructor'),
    await person('Ada'),
    await person('Lin'),
  ]
  const word = uniqueWord()
  const found = async () => {
    const response = await request.get(`/v1/courses?q=${word}`)
    return ((await response.json()) as { items: Schemas['CourseCard'][] }).items.map((item) => item.id)
  }

  const written = await instructor.call<Course>(
    'POST',
    '/instructor/courses',
    draft({ title: `Knots ${word}` }),
  )
  expect(written.status).toBe('draft')
  expect((await request.get(`/v1/courses/${written.slug}`)).status()).toBe(404)
  expect(await found()).toEqual([])

  const course = await instructor.call<Course>('POST', `/instructor/courses/${written.id}/publish`)
  expect(course.status).toBe('published')
  expect((await request.get(`/v1/courses/${course.slug}`)).status()).toBe(200)
  await expect.poll(found, { timeout: 5000 }).toEqual([course.id])

  const order = await owner.order(course)
  await owner.pay(order, 'tok_ok')
  await owner.sees(order, 'completed', 'captured')

  await instructor.call('POST', `/instructor/courses/${course.id}/withdraw`)
  await expect.poll(found, { timeout: 5000 }).toEqual([])
  expect((await request.get(`/v1/courses/${course.slug}`)).status()).toBe(404)
  expect(await late.refused('PUT', `/cart/items/${course.id}`)).toEqual({
    status: 409,
    code: 'course_unavailable',
  })

  const kept = await owner.call<Schemas['OwnedCourse']>('GET', `/library/${course.id}`)
  expect(kept.lessons.map((lesson) => lesson.title)).toEqual(['The bowline', 'The cleat hitch'])
})

test('J8 the second of two editors gets a version conflict', async ({ person }) => {
  const instructor = await person('Noor', 'instructor')
  const read = await instructor.call<Course>('POST', '/instructor/courses', draft())
  const path = `/instructor/courses/${read.id}`

  const first = await instructor.call<Course>('PUT', path, {
    ...draft({ title: 'First' }),
    version: read.version,
  })
  expect(first.version).toBeGreaterThan(read.version)
  expect(
    await instructor.refused('PUT', path, { ...draft({ title: 'Second' }), version: read.version }),
  ).toEqual({
    status: 409,
    code: 'version_conflict',
  })
  expect((await instructor.call<Course>('GET', path)).title).toBe('First')
  await instructor.call('PUT', path, { ...draft({ title: 'Second' }), version: first.version })
})
