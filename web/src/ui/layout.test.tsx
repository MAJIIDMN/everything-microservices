import { onlineManager } from '@tanstack/react-query'
import { act } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import { categories, list } from '../test/data'
import { open, screen } from '../test/render'
import { answer } from '../test/server'

afterEach(() => onlineManager.setOnline(true))

beforeEach(() => {
  answer('listCategories', categories)
  answer('listCourses', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
})

test('an unknown address leads back to the courses', async () => {
  open('/nowhere')
  expect(await screen.findByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  expect(screen.getByRole('link', { name: 'Browse courses' })).toHaveAttribute('href', '/courses')
  expect(document.title).toBe('There is nothing at this address | Syllabus')
})

test('a bar tells that the browser is offline', async () => {
  open('/')
  expect(screen.queryByText(/You are offline/)).toBeNull()
  act(() => onlineManager.setOnline(false))
  expect(screen.getByText(/You are offline/)).toBeVisible()
})

test('a chosen theme stays, and the theme of the system needs no choice', async () => {
  const { user } = open('/')
  await user.click(screen.getByRole('button', { name: 'Dark theme' }))
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(localStorage.getItem('theme')).toBe('dark')
  await user.click(screen.getByRole('button', { name: 'Light theme' }))
  expect(document.documentElement.dataset.theme).toBeUndefined()
  expect(localStorage.getItem('theme')).toBeNull()
})
