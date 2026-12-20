import { useId, type ReactElement, type ReactNode } from 'react'

export function Tabs<T extends string>(props: {
  label: string
  options: Record<T, string>
  value: T
  onChange: (value: T) => void
  disabled?: boolean
  segmented?: boolean
  extra?: ReactNode
  children: ReactNode
}): ReactElement {
  const id = useId()
  const items = Object.keys(props.options) as T[]
  return (
    <>
      <div className={props.segmented ? 'pa-segment' : 'pa-subnav'}>
        <div role='tablist' aria-label={props.label}>
          {items.map((item, index) => (
            <button
              key={item}
              type='button'
              role='tab'
              id={`${id}-${item}`}
              aria-selected={props.value === item}
              aria-controls={id}
              tabIndex={props.value === item ? 0 : -1}
              disabled={props.disabled}
              onClick={() => {
                if (props.value !== item) props.onChange(item)
              }}
              onKeyDown={(event) => {
                let next: number
                switch (event.key) {
                  case 'ArrowLeft':
                    next = (index + items.length - 1) % items.length
                    break
                  case 'ArrowRight':
                    next = (index + 1) % items.length
                    break
                  case 'Home':
                    next = 0
                    break
                  case 'End':
                    next = items.length - 1
                    break
                  default:
                    return
                }
                event.preventDefault()
                const tab =
                  event.currentTarget.parentElement?.querySelectorAll('button')[
                    next
                  ]
                tab?.focus()
                tab?.click()
              }}
            >
              {props.options[item]}
            </button>
          ))}
        </div>
        {props.extra}
      </div>
      <div role='tabpanel' id={id} aria-labelledby={`${id}-${props.value}`}>
        {props.children}
      </div>
    </>
  )
}
