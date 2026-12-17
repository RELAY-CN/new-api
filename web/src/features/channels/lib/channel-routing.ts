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

import { CHANNEL_STATUS } from '../constants'
import type { Channel } from '../types'
import { parseGroupsList, parseModelsList } from './channel-utils'

export type ChannelRouting = Pick<
  Channel,
  'id' | 'group' | 'models' | 'status' | 'priority' | 'weight' | 'tag'
>
export type RoutingDraft =
  | ChannelRouting
  | (({ id: number } | { tag: string }) &
      Pick<ChannelRouting, 'priority' | 'weight'>)

type Tier = { total: number; count: number; hasZero: boolean }

// 按分组与模型独立计算，批量修改必须先替换整组草稿，不能只改当前行。
export function routingShares(channels: ChannelRouting[], draft: RoutingDraft) {
  const rows =
    'models' in draft
      ? [...channels.filter((c) => c.id !== draft.id), draft]
      : channels
  const routes = new Map<
    string,
    { highest: number; tiers: Map<number, Tier> }
  >()
  const targets = []
  for (const channel of rows) {
    if (channel.status !== CHANNEL_STATUS.ENABLED) continue
    const selected =
      'id' in draft ? channel.id === draft.id : channel.tag === draft.tag
    const priority =
      (selected ? draft.priority : undefined) ?? channel.priority ?? 0
    const weight = (selected ? draft.weight : undefined) ?? channel.weight ?? 0
    const models = new Set(parseModelsList(channel.models))
    for (const group of new Set(parseGroupsList(channel.group))) {
      for (const model of models) {
        const key = JSON.stringify([group, model])
        let route = routes.get(key)
        if (!route) {
          route = { highest: priority, tiers: new Map() }
          routes.set(key, route)
        }
        route.highest = Math.max(route.highest, priority)
        let tier = route.tiers.get(priority)
        if (!tier) {
          tier = { total: 0, count: 0, hasZero: false }
          route.tiers.set(priority, tier)
        }
        tier.total += weight
        tier.count++
        tier.hasZero ||= weight === 0
        if (selected) {
          targets.push({
            id: channel.id,
            group,
            model,
            priority,
            weight,
            route,
            tier,
          })
        }
      }
    }
  }
  return targets.map(({ id, group, model, priority, weight, route, tier }) => {
    const effective = weight + Number(tier.hasZero)
    const total = tier.total + (tier.hasZero ? tier.count : 0)
    const tierShare = effective / total
    return {
      id,
      group,
      model,
      priority,
      highest: route.highest,
      effective,
      total,
      tierShare,
      share: priority === route.highest ? tierShare : 0,
    }
  })
}
