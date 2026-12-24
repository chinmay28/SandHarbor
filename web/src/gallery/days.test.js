import { test } from 'node:test'
import assert from 'node:assert/strict'
import { dayKey, dayLabel, monthLabel, groupByDay, yearsOf, monthHeight, gridFor, formatBytes } from './days.js'

const now = new Date(2026, 11, 24, 10, 0, 0)

test('a day is named for how long ago it was', () => {
  assert.equal(dayLabel(new Date(2026, 11, 24, 1), now), 'Today')
  assert.equal(dayLabel(new Date(2026, 11, 23, 23), now), 'Yesterday')
  assert.equal(dayLabel(new Date(2026, 11, 19), now), 'Sat 19 Dec')
  assert.equal(dayLabel(new Date(2019, 6, 4), now), 'Thu 4 Jul 2019')
  // Yesterday across a month and a year.
  assert.equal(dayLabel(new Date(2025, 11, 31), new Date(2026, 0, 1)), 'Yesterday')
})

test('keys and month names', () => {
  assert.equal(dayKey(new Date(2026, 0, 5)), '2026-01-05')
  assert.equal(monthLabel('2026-12'), 'December 2026')
  assert.equal(monthLabel('2019-07'), 'July 2019')
})

test('items group into days and keep their place in the list', () => {
  const at = (d, h) => new Date(2026, 11, d, h).toISOString()
  const days = groupByDay([
    { id: 'a', taken: at(24, 9) }, { id: 'b', taken: at(24, 8) },
    { id: 'c', taken: at(19, 16) },
  ], now)
  assert.deepEqual(days.map((d) => d.label), ['Today', 'Sat 19 Dec'])
  assert.deepEqual(days[0].items.map((i) => i.id), ['a', 'b'])
  assert.equal(days[1].items[0].index, 2)
  assert.deepEqual(groupByDay([], now), [])
})

test('years, newest first, each with its first month', () => {
  const months = [{ key: '2026-12' }, { key: '2026-11' }, { key: '2025-03' }, { key: '2019-07' }]
  assert.deepEqual(yearsOf(months), [
    { year: '2026', month: '2026-12' }, { year: '2025', month: '2025-03' }, { year: '2019', month: '2019-07' },
  ])
})

test('a month holds its place before it loads', () => {
  assert.equal(monthHeight(7, 3, 100, 2, 40), 40 + 3 * 100 + 2 * 2)
  assert.equal(monthHeight(0, 3, 100, 2, 40), 40)
})

test('the grid never drops below three columns', () => {
  assert.deepEqual(gridFor(390, 150, 2), { columns: 3, tile: 128 })
  assert.equal(gridFor(1000, 150, 4).columns, 6)
  assert.equal(gridFor(200, 150, 2).columns, 3)
})

test('sizes', () => {
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(3.1 * 1024 * 1024), '3.1 MB')
  assert.equal(formatBytes(250 * 1024), '250 KB')
})
