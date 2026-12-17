import { Search } from 'lucide-react'
import { useEffect, useRef, useState, type ReactElement } from 'react'
import { z } from 'zod'

import { pageSchema, readParent, type ParentAPI, type Text } from './api'

const channelSchema = z.object({
  channel_id: z.string().min(1),
  name: z.string(),
  version: z.number().int().nonnegative(),
  parent_id: z.number().int().nonnegative(),
  enabled: z.boolean(),
})
export type ChannelOption = z.infer<typeof channelSchema>

export function ChannelChoice(props: {
  api: ParentAPI['api']
  t: Text
  selected?: ChannelOption
  onSelect: (choice?: ChannelOption) => void
}): ReactElement {
  const { t, selected } = props
  const [search, setSearch] = useState('')
  const [items, setItems] = useState<ChannelOption[]>([])
  const [message, setMessage] = useState('')
  const current = useRef<AbortController | null>(null)
  useEffect(() => () => current.current?.abort(), [])
  async function load(): Promise<void> {
    current.current?.abort()
    const request = new AbortController()
    current.current = request
    props.onSelect()
    setItems([])
    setMessage(t('Loading...'))
    try {
      const result = await readParent(
        props.api,
        'channels',
        { q: search, page: 1, limit: 100 },
        request.signal
      )
      const choices = pageSchema
        .parse(result)
        .items.map((item) => channelSchema.parse(item))
      if (request.signal.aborted) return
      const available = choices.filter(
        (item) => item.parent_id === 0 && item.enabled
      )
      setItems(available)
      setMessage(available.length ? '' : t('No results'))
    } catch {
      if (!request.signal.aborted) {
        setMessage(t('Could not load records. Refresh to retry.'))
      }
    }
  }
  return (
    <div className='pa-row pa-span'>
      <span>{t('Client channels')}</span>
      <input
        placeholder={t('Search')}
        aria-label={t('Client channels')}
        value={search}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
            e.preventDefault()
            void load()
          }
        }}
        onChange={(e) => setSearch(e.target.value)}
      />
      <button
        type='button'
        onClick={() => void load()}
        title={t('Search')}
        aria-label={t('Search')}
      >
        <Search />
      </button>
      {items.length > 0 && (
        <select
          aria-label={t('Bind')}
          value={selected?.channel_id ?? ''}
          onChange={(e) =>
            props.onSelect(
              items.find((item) => item.channel_id === e.target.value)
            )
          }
        >
          <option value=''>—</option>
          {items.map((item) => (
            <option key={item.channel_id} value={item.channel_id}>
              {item.name} · {item.channel_id}
            </option>
          ))}
        </select>
      )}
      {message && <span role='status'>{message}</span>}
    </div>
  )
}
