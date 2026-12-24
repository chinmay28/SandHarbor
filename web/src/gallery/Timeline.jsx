import React, { useEffect, useRef, useState } from 'react'
import { COLORS } from './ui'
import { api } from './api'
import { Days, layoutFor, useWidth } from './Grid'
import { monthHeight, monthLabel, yearsOf } from './days'

const HEADING = 44

/* One month of the timeline. It holds its place at the height its count
   implies, and asks for its pictures when it comes near the window. */
function Month({ month, layout, cache, selection, onOpen, onToggle, register }) {
  const ref = useRef(null)
  const [items, setItems] = useState(() => cache.get(month.key) || null)
  const [error, setError] = useState('')

  useEffect(() => register(month.key, ref.current), [month.key, register])

  useEffect(() => {
    if (items || !ref.current) return undefined
    const ctl = new AbortController()
    const io = new IntersectionObserver((entries) => {
      if (!entries.some((e) => e.isIntersecting)) return
      io.disconnect()
      api.month(month.key, ctl.signal).then((resp) => {
        cache.set(month.key, resp.items)
        setItems(resp.items)
      }).catch((err) => { if (err.name !== 'AbortError') setError(err.message) })
    }, { rootMargin: '900px 0px' })
    io.observe(ref.current)
    return () => { io.disconnect(); ctl.abort() }
  }, [month.key, items, cache])

  return (
    <div ref={ref} data-month={month.key}
      style={{ minHeight: items ? undefined : `${monthHeight(month.count, layout.columns, layout.tile, layout.gap, HEADING)}px` }}>
      {!items && (
        <p style={{ margin: 0, padding: '14px', fontSize: '15px', fontWeight: 650, color: error ? '#fca5a5' : COLORS.textDim }}>
          {error || monthLabel(month.key)}
        </p>
      )}
      {items && <Days items={items} layout={layout} selection={selection} onToggle={onToggle}
        onOpen={(list, index) => onOpen(list, index, month.key)} />}
    </div>
  )
}

/* The whole library by date, newest first, with a rail of years to jump by. */
export default function Timeline({ timeline, cache, selection, onOpen, onToggle, wide }) {
  const [ref, width] = useWidth()
  const layout = layoutFor(width)
  const nodes = useRef(new Map())
  const register = useRef((key, node) => {
    if (node) nodes.current.set(key, node)
    return () => nodes.current.delete(key)
  }).current
  const years = yearsOf(timeline.months)
  const [year, setYear] = useState(years[0]?.year)

  // Which year is at the top of the window, for the rail.
  useEffect(() => {
    const on = () => {
      let current = years[0]?.year
      for (const m of timeline.months) {
        const node = nodes.current.get(m.key)
        if (node && node.getBoundingClientRect().top <= 120) current = m.key.slice(0, 4)
      }
      setYear(current)
    }
    const scroller = document.getElementById('gallery-scroll')
    scroller?.addEventListener('scroll', on, { passive: true })
    return () => scroller?.removeEventListener('scroll', on)
  }, [timeline.months]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!timeline.months.length) {
    return (
      <div style={{ padding: '64px 24px', textAlign: 'center', color: COLORS.textDim, lineHeight: 1.5 }}>
        <p style={{ margin: 0, fontSize: '18px', color: COLORS.text, fontWeight: 650 }}>No pictures here yet</p>
        <p style={{ margin: '8px 0 0', fontSize: '15px' }}>Upload some, or choose other folders to show in Settings.</p>
      </div>
    )
  }

  return (
    <div style={{ display: 'flex', alignItems: 'flex-start' }}>
      <div ref={ref} style={{ flex: 1, minWidth: 0 }}>
        {width > 0 && timeline.months.map((m) => (
          <Month key={m.key} month={m} layout={layout} cache={cache} selection={selection}
            onOpen={onOpen} onToggle={onToggle} register={register} />
        ))}
      </div>
      {years.length > 1 && (
        <nav aria-label="Years" style={{ position: 'sticky', top: '12px', flexShrink: 0, width: wide ? '56px' : '44px',
          display: 'flex', flexDirection: 'column', alignItems: 'flex-end', maxHeight: 'calc(100vh - 160px)', overflowY: 'auto' }}>
          {years.map((y) => (
            <button key={y.year} type="button" aria-current={y.year === year ? 'true' : undefined}
              onClick={() => nodes.current.get(y.month)?.scrollIntoView({ block: 'start' })}
              style={{ minHeight: '32px', padding: '0 8px', background: 'none', border: 0, fontSize: '12px',
                color: y.year === year ? COLORS.accentBright : COLORS.textDim, fontWeight: y.year === year ? 700 : 400 }}>
              {y.year}
            </button>
          ))}
        </nav>
      )}
    </div>
  )
}
