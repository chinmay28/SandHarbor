import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  assignedTo, enforceMark, enforcePartName, enforceVerdict, policiesStatusLine, policySummary, quotaFromInput, quotaOverParent, quotaShortfall,
  quotaToInput, replicaSchemeName, tightestQuota,
} from './storagePolicy.js'

test('a quota is read from the field and its unit', () => {
  assert.equal(quotaFromInput('', 'GB'), 0)
  assert.equal(quotaFromInput('  ', 'GB'), 0)
  assert.equal(quotaFromInput('10', 'GB'), 10 * 2 ** 30)
  assert.equal(quotaFromInput('1.5', 'TB'), 1.5 * 2 ** 40)
  assert.equal(quotaFromInput('500', 'MB'), 500 * 2 ** 20)
  assert.equal(quotaFromInput('ten', 'GB'), null)
  assert.equal(quotaFromInput('-1', 'GB'), null)
  assert.equal(quotaFromInput('0', 'GB'), null)
})

test('a stored quota goes back in the field in the unit that suits it', () => {
  assert.deepEqual(quotaToInput(0), { value: '', unit: 'GB' })
  assert.deepEqual(quotaToInput(10 * 2 ** 30), { value: '10', unit: 'GB' })
  assert.deepEqual(quotaToInput(2 * 2 ** 40), { value: '2', unit: 'TB' })
  assert.deepEqual(quotaToInput(500 * 2 ** 20), { value: '500', unit: 'MB' })
  const round = quotaToInput(quotaFromInput('1.5', 'GB'))
  assert.equal(quotaFromInput(round.value, round.unit), 1.5 * 2 ** 30)
})

test('a policy is summed up by what it sets', () => {
  assert.equal(policySummary({}), 'Sets nothing yet')
  assert.equal(policySummary({ accounts: ['a', 'b', 'c'] }), '3 clouds')
  assert.equal(
    policySummary({
      accounts: ['a', 'b', 'c', 'd', 'e'], scheme: '3-of-5', replicate: true,
      replica_accounts: ['x'], quota_bytes: 10 * 2 ** 30,
    }),
    '5 clouds, 3-of-5 · replicated to 1 cloud of its own · 10 GB quota')
  assert.equal(policySummary({ replicate: false }), 'not replicated')
  assert.equal(policySummary({ replicate: true }), 'replicated')
})

test('a replication code is spelled the way the API reads it', () => {
  assert.equal(replicaSchemeName({}), '')
  assert.equal(replicaSchemeName({ replica_data_shards: 1, replica_total_shards: 1 }), 'whole')
  assert.equal(replicaSchemeName({ replica_data_shards: 2, replica_total_shards: 3 }), '2-of-3')
})

test('the settings line counts policies and the folders they are on', () => {
  assert.equal(policiesStatusLine(null), '…')
  assert.equal(policiesStatusLine([]), 'None')
  assert.equal(policiesStatusLine([{ folders: [{ dir: '/a' }] }, { folders: [] }]), '2 · on 1 folder')
})

test('a folder\'s own policy is found among the policies', () => {
  const policies = [{ id: 'p', folders: [{ dir: '/a' }] }, { id: 'q', folders: [{ dir: '/a/b' }] }]
  assert.equal(assignedTo(policies, '/a/b').id, 'q')
  assert.equal(assignedTo(policies, '/c'), null)
})

test('the tightest quota up the tree is the one that binds', () => {
  const standing = {
    quotas: [
      { dir: '/team/bob', policy: 'Person', limit: 600, used: 400 },
      { dir: '/team', policy: 'Team', limit: 1000, used: 900 },
    ],
  }
  assert.equal(tightestQuota(standing).dir, '/team')
  assert.equal(tightestQuota(standing).free, 100)
  assert.equal(quotaShortfall(standing, 100), null)
  assert.match(quotaShortfall(standing, 150), /^\/team is limited to/)
  assert.equal(quotaShortfall(null, 150), null)
  assert.equal(tightestQuota({ quotas: [{ dir: '/x', limit: 10, used: 50 }] }).free, 0)
})

test('a quota larger than one enclosing it is caught before the save', () => {
  const above = { quotas: [{ dir: '/team', policy: 'Team', limit: 1000, used: 0 }] }
  assert.equal(quotaOverParent(above, 1000), null)
  assert.equal(quotaOverParent(above, 0), null)
  assert.match(quotaOverParent(above, 2000), /cannot be allowed more/)
  assert.equal(quotaOverParent(null, 2000), null)
})

test('an enforcement precheck is summed up by whether it can go ahead', () => {
  assert.equal(enforceVerdict(null), null)
  assert.equal(enforceVerdict({ possible: true, checks: [{ part: 'clouds', state: 'todo', detail: 'x' }] }), null)

  const quota = { part: 'quota', state: 'blocked', detail: '/a is over its quota.' }
  assert.deepEqual(
    enforceVerdict({ possible: true, checks: [{ part: 'clouds', state: 'todo' }, quota] }),
    { tone: 'warn', text: 'This can go ahead, but not everything will be in line after: /a is over its quota.' })

  assert.deepEqual(
    enforceVerdict({ possible: false, blocked: true, reason: 'Two clouds are not connected.', checks: [] }),
    { tone: 'error', text: 'Two clouds are not connected.' })
  assert.deepEqual(
    enforceVerdict({ possible: false, blocked: false, reason: 'Nothing to do: all 3 files are in place.', checks: [] }),
    { tone: 'success', text: 'Nothing to do: all 3 files are in place.' })
})

test('each line of a precheck has a mark and a heading', () => {
  assert.equal(enforceMark('blocked').tone, 'error')
  assert.equal(enforceMark('todo').glyph, '→')
  assert.equal(enforceMark('something new').tone, 'info')
  assert.equal(enforcePartName('clouds'), 'Default clouds')
  assert.equal(enforcePartName('other'), 'other')
})
