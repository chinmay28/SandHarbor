/* The arithmetic of looking closer at a picture: how far it may be enlarged,
   how far it may be dragged, and where it ends up when two fingers move.
   Nothing here touches the page, so all of it is tested.

   A view is { scale, x, y }: the picture is drawn centred in its box, enlarged
   by scale, then moved by (x, y) pixels. Points are measured from the box's
   centre. */

export const MIN_SCALE = 1
export const MAX_SCALE = 8
/* What a double tap enlarges to. */
export const TAP_SCALE = 2.5

export const REST = Object.freeze({ scale: 1, x: 0, y: 0 })

export const clampScale = (scale) => Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale))

/* The view with its offset held inside what the picture allows: an edge of
   the picture is never dragged in past the edge of the box, and a picture
   smaller than the box in one direction stays centred in it. size is the
   picture as drawn at scale 1; box is what it is drawn in. */
export function clamp(view, size, box) {
  const scale = clampScale(view.scale)
  const reachX = Math.max(0, (size.width * scale - box.width) / 2)
  const reachY = Math.max(0, (size.height * scale - box.height) / 2)
  return {
    scale,
    // || 0: a picture that cannot move sits at 0, not at -0.
    x: Math.min(reachX, Math.max(-reachX, view.x)) || 0,
    y: Math.min(reachY, Math.max(-reachY, view.y)) || 0,
  }
}

/* The view enlarged to scale so that the part of the picture under point
   stays under it — what makes a pinch feel like holding the picture. */
export function zoomAbout(view, scale, point) {
  const next = clampScale(scale)
  const ratio = next / view.scale
  return {
    scale: next,
    x: point.x - (point.x - view.x) * ratio,
    y: point.y - (point.y - view.y) * ratio,
  }
}

const middle = (a, b) => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 })
const apart = (a, b) => Math.hypot(a.x - b.x, a.y - b.y)

/* Two fingers that were at `from` and are now at `to`: the picture grows by
   as much as they spread, about the point between them, and follows that
   point as it moves. */
export function pinch(view, from, to) {
  const before = apart(from[0], from[1])
  if (before === 0) return view
  const was = middle(from[0], from[1])
  const now = middle(to[0], to[1])
  const zoomed = zoomAbout(view, view.scale * (apart(to[0], to[1]) / before), was)
  return { scale: zoomed.scale, x: zoomed.x + now.x - was.x, y: zoomed.y + now.y - was.y }
}

/* A double tap: closer, at the place tapped, or back to the whole picture. */
export function toggle(view, point) {
  return view.scale > 1.01 ? { ...REST } : zoomAbout(view, TAP_SCALE, point)
}

/* What a finger that went down and came up again meant, at rest scale:
   'tap', 'newer' (dragged right), 'older' (dragged left), or nothing. */
export function gesture(dx, dy, ms) {
  const far = Math.hypot(dx, dy)
  if (far < 10 && ms < 350) return 'tap'
  if (Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy) * 1.5) return dx > 0 ? 'newer' : 'older'
  return null
}
