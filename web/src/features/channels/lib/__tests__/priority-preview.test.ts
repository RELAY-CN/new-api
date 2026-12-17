/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { expect, test } from 'vitest'

import type { Channel } from '../../types'
import {
  applyPriorityPreview,
  previewPriorityDrop,
} from '../channel-priority-order'
import { routingShares } from '../channel-routing'

test('new sessions use the highest enabled tier for each group and model', () => {
  const draft = {
    id: 1,
    priority: 1,
    weight: 4,
    group: 'a,b',
    models: 'x,y',
    status: 1,
  }
  const peers = [
    { ...draft, priority: 10 },
    { ...draft, id: 2, group: 'a', weight: 1 },
    { ...draft, id: 3, group: 'a' },
    { ...draft, id: 4, models: 'y', priority: 2 },
    { ...draft, id: 5, priority: 3, status: 2 },
  ]
  const rows = routingShares(peers, draft)
  expect(
    rows.map((r) => [r.group, r.model, r.highest, r.share, r.tierShare])
  ).toEqual([
    ['a', 'x', 1, 4 / 9, 4 / 9],
    ['a', 'y', 2, 0, 4 / 9],
    ['b', 'x', 1, 1, 1],
    ['b', 'y', 2, 0, 1],
  ])
  expect(routingShares(peers, { ...draft, status: 2 })).toEqual([])
})

test('zero adjusts all weights in its own tier and tag changes apply together', () => {
  const first = {
    id: 1,
    priority: 0,
    weight: 4,
    group: 'a',
    models: 'x,x',
    status: 1,
    tag: 't',
  }
  const peers = [
    first,
    { ...first, id: 2 },
    { ...first, id: 3, tag: 'other', weight: 1 },
  ]
  expect(
    routingShares(peers, { tag: 't', weight: 0 }).map((r) => r.share)
  ).toEqual([1 / 4, 1 / 4])
  expect(routingShares(peers, { id: 3, priority: 1 })[0].share).toBe(1)
  expect(routingShares(peers, { ...first, id: 0, group: 'new' })[0].share).toBe(
    1
  )
})

const channels = [
  { id: 4, priority: 100 },
  { id: 3, priority: 80 },
  { id: 2, priority: 80 },
  { id: 1, priority: 0 },
] as Channel[]

test('before and after target the entire equal-priority tier', () => {
  expect(
    previewPriorityDrop(
      channels,
      { id: 1, target_id: 2, position: 'before' },
      true
    ).map((c) => c.id)
  ).toEqual([4, 1, 3, 2])
  expect(
    previewPriorityDrop(
      channels,
      { id: 4, target_id: 3, position: 'after' },
      true
    ).map((c) => c.id)
  ).toEqual([3, 2, 4, 1])
  expect(channels.map((c) => c.id)).toEqual([4, 3, 2, 1])
})

test('ascending view reverses tier boundaries but preserves the ID tie break', () => {
  const ascending = [...channels].sort(
    (a, b) => (a.priority ?? 0) - (b.priority ?? 0) || b.id - a.id
  )
  expect(
    previewPriorityDrop(
      ascending,
      { id: 4, target_id: 3, position: 'after' },
      false
    ).map((c) => c.id)
  ).toEqual([1, 4, 3, 2])
  expect(
    previewPriorityDrop(
      channels,
      { id: 4, target_id: 3, position: 'same' },
      true
    ).map((c) => c.id)
  ).toEqual([4, 3, 2, 1])
})

test('server preview applies visible changes and keeps deterministic null-zero ordering', () => {
  const preview = applyPriorityPreview(
    channels,
    {
      revision: 'next',
      changes: [],
      items: [
        { id: 4, priority: null },
        { id: 3, priority: 80 },
        { id: 2, priority: 80 },
        { id: 1, priority: 90 },
      ],
    },
    true
  )
  expect(preview.map((c) => [c.id, c.priority])).toEqual([
    [1, 90],
    [3, 80],
    [2, 80],
    [4, 0],
  ])
  expect(channels[0].priority).toBe(100)
})
