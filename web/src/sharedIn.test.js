import { test } from 'node:test'
import assert from 'node:assert/strict'
import { describeShared, sharingApp } from './sharedIn.js'

test('one shared file is named, several are counted', () => {
  assert.equal(describeShared([{ name: 'IMG_1.jpg', size: 2048 }]), 'IMG_1.jpg, 2 KB')
  assert.equal(describeShared([{ name: 'a', size: 1024 }, { name: 'b', size: 1024 }]), '2 files, 2 KB')
})

test('a size is only given when every file has one', () => {
  assert.equal(describeShared([{ name: 'a.pdf', size: -1 }]), 'a.pdf')
  assert.equal(describeShared([{ name: 'a', size: 5 }, { name: 'b', size: -1 }]), '2 files')
  assert.equal(describeShared([]), 'Nothing')
  assert.equal(describeShared(), 'Nothing')
})

test('only an app that takes shares counts as one', () => {
  const full = { openSettings() {}, incoming() {}, takeShared() {} }
  assert.equal(sharingApp(full), full)
  // The app before it could: the page behaves as in a browser.
  assert.equal(sharingApp({ openSettings() {} }), null)
  assert.equal(sharingApp(null), null)
})
