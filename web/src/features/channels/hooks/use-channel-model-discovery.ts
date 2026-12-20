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
import { useCallback, useEffect, useRef, useState } from 'react'

import { createServerError } from '@/lib/server-error-message'

import { fetchModels, fetchUpstreamModels } from '../api'
import type { KeyModelResult } from '../types'

type DiscoveryState = {
  status: 'idle' | 'loading' | 'success' | 'error' | 'stale' | 'choosing'
  models: string[]
  choices?: KeyModelResult[]
  error?: unknown
}

export type ChannelModelDiscoveryRequest =
  | { kind: 'saved'; channelId: number }
  | { kind: 'preview'; data: Parameters<typeof fetchModels>[0] }

type ChannelModelDiscoveryProps = {
  enabled: boolean
  request: ChannelModelDiscoveryRequest
  keyStatus?: Record<string, number>
}

export function useChannelModelDiscovery(props: ChannelModelDiscoveryProps) {
  const [state, setState] = useState<DiscoveryState>({
    status: 'idle',
    models: [],
  })
  const sequence = useRef(0)

  // 切换请求或停用密钥时，旧结果不能继续参与模型选择。
  const [source, setSource] = useState(props)
  if (
    source.enabled !== props.enabled ||
    source.request !== props.request ||
    source.keyStatus !== props.keyStatus
  ) {
    setSource(props)
    setState({
      status: !props.enabled || state.status === 'idle' ? 'idle' : 'stale',
      models: [],
    })
  }
  useEffect(() => {
    return () => {
      sequence.current += 1
    }
  }, [props.enabled, props.request, props.keyStatus])

  const fetch = useCallback(async () => {
    if (!props.enabled) return
    const requestSequence = ++sequence.current
    setState((previous) => ({ status: 'loading', models: previous.models }))
    try {
      const response =
        props.request.kind === 'saved'
          ? await fetchUpstreamModels(props.request.channelId)
          : await fetchModels(props.request.data)
      if (requestSequence !== sequence.current) return
      if (!response.success) {
        throw createServerError(response, 'Failed to fetch models')
      }
      if (response.key_results?.length) {
        setState((previous) => ({
          status: 'choosing',
          models: previous.models,
          choices: response.key_results,
        }))
      } else {
        setState({ status: 'success', models: response.data ?? [] })
      }
    } catch (error) {
      if (requestSequence !== sequence.current) return
      setState((previous) => ({
        status: 'error',
        models: previous.models,
        error,
      }))
    }
  }, [props.enabled, props.request])

  function select(models?: string[]) {
    setState((previous) => ({
      status: models || previous.models.length ? 'success' : 'idle',
      models: models ?? previous.models,
    }))
  }

  return { ...state, fetch, select }
}
