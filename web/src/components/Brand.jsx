import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { COLORS, FONT } from '../theme'
import { APP_VERSION } from '../version'
import { fitLockup } from '../lockupFit'

/* The phone header's mark, and the gap between it and the name. */
const MARK_SIZE = 34
const MARK_GAP = 8

/* The brand lockup: mark, then the name over the running version. The version
   belongs here rather than in a footer — it's the first thing you want when
   something looks wrong, and it tells you at a glance whether the build you're
   looking at is the one you just deployed. */
export function Brand({ size = 'md', inline = false }) {
  const large = size === 'lg'

  /* The phone header's lockup: a bigger mark, the name, and the version in
     small print tucked under it — present, but sized as the footnote it is
     rather than a line competing with the name.

     The name scales with the screen rather than being dropped, and then
     with the room: this fills the width the header gives it and fits itself
     to that, so the name is whole whatever else is in the row. See
     lockupFit.js for what gives way, and in what order. */
  const { box, name, fit } = useLockupFit(inline)
  if (inline) {
    return (
      <span ref={box} style={{
        display: 'flex', alignItems: 'center', gap: `${MARK_GAP}px`,
        flex: '1 1 0', minWidth: 0, overflow: 'hidden',
      }}>
        {fit.mark && (
          <img
            src="/icon-192.png"
            alt=""
            aria-hidden="true"
            style={{
              width: `${MARK_SIZE}px`, height: `${MARK_SIZE}px`,
              borderRadius: '8px', display: 'block', flexShrink: 0,
            }}
          />
        )}
        <span style={{ display: 'flex', flexDirection: 'column', lineHeight: 1.1, minWidth: 0 }}>
          {/* Tracking and gap in ems, not the viewport's units the size is
              in: the name's width then follows its size exactly, which is
              what lets a measured width be turned into a size that fits. */}
          <Wordmark
            innerRef={name}
            fontSize={`calc(clamp(12.5px, 4vw, 17px) * ${fit.scale})`}
            tracking="0.1375em"
            scriptGap="0.13em"
          />
          <span style={{
            fontFamily: FONT.mono,
            fontVariantNumeric: 'tabular-nums',
            fontSize: '8.5px',
            letterSpacing: '0.04em',
            color: COLORS.textMuted,
            whiteSpace: 'nowrap',
            marginTop: '1px',
          }}>{APP_VERSION}</span>
        </span>
      </span>
    )
  }

  return (
    <span style={{
      display: 'inline-flex',
      // The mark sits centred on the two-line text block. Hung from the top it
      // lined up with nothing: it was shorter than name-plus-version, so it
      // rode high against SAND and left the version line dangling under it.
      alignItems: 'center',
      gap: large ? '12px' : '9px',
    }}>
      <img
        src="/icon-192.png"
        alt=""
        aria-hidden="true"
        style={{
          width: large ? '44px' : '26px',
          height: large ? '44px' : '26px',
          borderRadius: large ? '10px' : '6px',
          display: 'block',
        }}
      />
      <span style={{ display: 'flex', flexDirection: 'column', lineHeight: 1.15 }}>
        {/* Two-tone wordmark, in two hands. SAND keeps the tracked-out
            monospace and the accent it has always had — the machine half of the
            name. Vault is written, in the handwriting face the platform has, and
            sits back in the text colour: the pair reads as one name, and the
            join between them is the point rather than a coincidence.

            A script is drawn joined, so the tracking that spaces SAND out has
            to come off it — letters set 5px apart stop being handwriting. It is
            set larger to compensate for a script's smaller x-height, and hangs
            on the same baseline via `alignItems: baseline` rather than being
            nudged with a magic number.

            The wordmark never wraps, so on a narrow screen it is the thing
            that decides how wide the header has to be — size and tracking come
            down with the viewport rather than pushing everything else off. */}
        <Wordmark
          fontSize={large ? 'clamp(20px, 6.4vw, 26px)' : 'clamp(13.5px, 4.4vw, 17px)'}
          tracking={large ? 'clamp(4px, 1.7vw, 7px)' : 'clamp(2px, 1vw, 4px)'}
          scriptGap={large ? '5px' : '3px'}
        />
        <span style={{
          fontFamily: FONT.mono,
          // Tabular figures so the number doesn't shimmy as the patch count
          // rolls over.
          fontVariantNumeric: 'tabular-nums',
          fontSize: large ? '11px' : '10px',
          fontWeight: 500,
          letterSpacing: '0.05em',
          color: COLORS.textMuted,
          marginTop: '2px',
        }}>{APP_VERSION}</span>
      </span>
    </span>
  )
}

/* Measures the phone lockup against the room it has, and answers how to
   draw it: { scale, mark }, as lockupFit.js decides them.

   `box` goes on the element that fills the room and `name` on the wordmark.
   The box takes its width from the header, never from what is in it, so
   refitting cannot change what is measured next and there is no loop to
   fall into. It is measured before the first paint, again whenever the room
   changes — a phone turned on its side, a control added to the row — and
   once more when the script face arrives, which is not the width its
   stand-in was. */
function useLockupFit(enabled) {
  const box = useRef(null)
  const name = useRef(null)
  const [fit, setFit] = useState({ scale: 1, mark: true })
  /* The size the name is drawn at now, so its measured width can be read
     back as the width it has at full size. */
  const drawn = useRef(1)
  drawn.current = fit.scale

  useLayoutEffect(() => {
    if (!enabled) return undefined
    const measure = () => {
      if (!box.current || !name.current) return
      const next = fitLockup({
        room: box.current.clientWidth,
        mark: MARK_SIZE + MARK_GAP,
        name: name.current.scrollWidth / drawn.current,
      })
      setFit((was) => (was.scale === next.scale && was.mark === next.mark ? was : next))
    }

    measure()
    const watch = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(measure)
    watch?.observe(box.current)
    const fonts = document.fonts
    fonts?.ready.then(measure)
    fonts?.addEventListener?.('loadingdone', measure)
    return () => {
      watch?.disconnect()
      fonts?.removeEventListener?.('loadingdone', measure)
    }
  }, [enabled])

  return { box, name, fit }
}

/* SAND Vault, in its two hands — see the note in Brand. Sized by whoever
   places it, since the header, the lock screen and a phone each want it at a
   different size. */
function Wordmark({ fontSize, tracking, scriptGap, innerRef }) {
  return (
    <span ref={innerRef} style={{
      display: 'inline-flex',
      alignItems: 'baseline',
      fontSize,
      whiteSpace: 'nowrap',
    }}>
      <span style={{
        fontFamily: FONT.mono,
        fontWeight: 700,
        letterSpacing: tracking,
        color: COLORS.accent,
      }}>SAND</span>
      <span style={{
        fontFamily: FONT.script,
        // Scripts sit small for their point size, and a swash can start
        // left of where the glyph is measured from — hence the size bump
        // and the room on the left for it to lean into. Tuned against the
        // face in web/fonts, where this lands the script's x-height near
        // SAND's cap height without letting it shout the mono down. It is
        // the one number to touch if the face ever changes — a script with
        // a smaller x-height wants noticeably more.
        fontSize: '1.35em',
        // The size bump would otherwise make this the tallest thing on the
        // line and push the row's top edge up above SAND's caps, with
        // nothing but leading in the gap — which is what threw the mark's
        // centring off. This brings the script's line box back down to the
        // same height as SAND's (1.35 × 0.85 ≈ 1.15), so the row is as
        // tall as the name and no taller. The glyphs can overhang it;
        // nothing here clips.
        lineHeight: 0.85,
        fontWeight: 500,
        // Deliberately not italic. Every face in the stack is already
        // written on a slant, so asking for italic on top of that makes
        // the browser synthesise a second one — a script sheared over
        // again, which is exactly as bad as it sounds.
        letterSpacing: '0.01em',
        paddingLeft: '0.08em',
        marginLeft: scriptGap,
        color: COLORS.textDim,
      }}>Vault</span>
    </span>
  )
}

/** How long the developer badge stays up when the header mark is tapped.
 *  Kept in sync with the fade/scale animation below — the CSS runs on its own
 *  clock, this unmounts it. */
const DEV_FLASH_MS = 3000

/* The developer credit mark. The artwork is a dark badge in its own right, so
   it stays dark regardless of surroundings and hangs off a hairline divider. */
export function DevMark({ bare = false }) {
  const [flash, setFlash] = useState(false)
  const [hover, setHover] = useState(false)

  useEffect(() => {
    if (!flash) return

    const timer = window.setTimeout(() => setFlash(false), DEV_FLASH_MS)
    // Nobody should be stuck waiting out an animation — Escape ends it early,
    // as does a click anywhere on the overlay.
    const onKey = (e) => { if (e.key === 'Escape') setFlash(false) }
    window.addEventListener('keydown', onKey)

    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('keydown', onKey)
    }
  }, [flash])

  return (
    <>
      <button
        type="button"
        aria-label="Show the developer badge"
        onClick={() => setFlash(true)}
        onMouseEnter={() => setHover(true)}
        onMouseLeave={() => setHover(false)}
        style={{
          display: 'inline-flex',
          flex: 'none',
          alignItems: 'center',
          justifyContent: 'center',
          // The badge itself stops reading below 36px, so the target grows
          // around it rather than the artwork growing with it.
          minWidth: '44px',
          minHeight: '44px',
          border: 0,
          // In the header the mark hangs off the nav on a hairline; standing
          // on its own there is nothing to divide it from, so drop the rule.
          borderLeft: bare ? 0 : `1px solid ${COLORS.border}`,
          borderRadius: 0,
          background: 'none',
          padding: bare ? 0 : '0 0 0 12px',
          marginLeft: bare ? 0 : '4px',
          cursor: 'pointer',
          WebkitTapHighlightColor: 'transparent',
        }}
      >
        {/* The button carries the label; the image would only repeat it. */}
        <img
          src="/dev-badge.png"
          alt=""
          aria-hidden="true"
          style={{
            display: 'block',
            // 36px is the smallest size the badge's wordmark still reads at —
            // below it the mark collapses into an anonymous dark dot.
            width: '36px',
            height: '36px',
            borderRadius: '50%',
            background: '#101010',
            boxShadow: hover
              ? `0 0 0 1px ${COLORS.accent}8c`
              : `0 0 0 1px ${COLORS.border}`,
            opacity: hover ? 1 : 0.8,
            transition: 'opacity 140ms ease, box-shadow 140ms ease',
          }}
        />
      </button>

      {flash && <DevFlash onDismiss={() => setFlash(false)} />}
    </>
  )
}

/* The badge thrown up full screen for a beat. Everything here is on one clock:
   the veil fades, the lockup lands with a small overshoot and drifts out.

   Portalled to the body so "full screen" stays true when the mark is tapped
   from inside the accounts drawer, whose transform would otherwise become what
   this measures itself against. */
function DevFlash({ onDismiss }) {
  return createPortal(
    <div
      onClick={onDismiss}
      className="sand-dev-veil"
      style={{
        position: 'fixed',
        inset: 0,
        // Above every other layer, modals included.
        zIndex: 200,
        display: 'grid',
        placeItems: 'center',
        padding: '32px',
        cursor: 'pointer',
        background: 'rgba(10, 14, 23, 0.78)',
        backdropFilter: 'saturate(1.2) blur(14px)',
        animation: 'sand-dev-veil 3s ease-in-out forwards',
      }}
    >
      <div
        className="sand-dev-lockup"
        style={{
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          gap: '22px',
          // The scale lives on the lockup so the badge and handle never drift
          // apart mid-animation.
          animation: 'sand-dev-badge 3s cubic-bezier(0.22, 1, 0.36, 1) forwards',
        }}
      >
        <img
          src="/dev-badge-full.png"
          alt="Built by CM Hegday — 0x434d"
          style={{
            width: 'min(64vmin, 26rem)',
            height: 'min(64vmin, 26rem)',
            borderRadius: '50%',
            boxShadow: `0 0 0 1px ${COLORS.border}, 0 24px 60px rgba(0,0,0,0.55)`,
          }}
        />
        {/* Monospace to echo the badge's own wordmark, tracked out so it reads
            as a signature under the mark rather than a line of body copy. */}
        <span style={{
          fontFamily: FONT.mono,
          fontSize: 'clamp(0.85rem, 3.2vmin, 1.1rem)',
          letterSpacing: '0.08em',
          color: COLORS.textMuted,
        }}>github.com/chinmay28</span>
      </div>
    </div>,
    document.body,
  )
}
