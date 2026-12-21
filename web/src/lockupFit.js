/* How the phone header's lockup — the mark, then the name — is made to fit
   the room the header has left for it.

   The header is one row: a menu button, the lockup, and the controls. The
   controls are 44px targets that do not give way, so the lockup gets what is
   left, and what is left changes with the phone's width, with how many
   controls there are, and with which script face the name is written in. The
   name is the one thing in the lockup that has to be read, so it is never the
   part that is cut off:

   - with room for everything, nothing changes;
   - short by a little, the name is set a little smaller, down to MIN_SCALE;
   - short by more than that, the mark goes and the name has the room to
     itself — a name beside no mark still says where you are, and a mark
     beside half a name does not.

   The arithmetic is here and the measuring is in Brand, so this can be held
   to its contract without a browser. */

/* As small as the name is set before the mark is dropped instead. Below this
   the script half stops being handwriting and starts being a smudge. */
export const MIN_SCALE = 0.85

/* Kept free at the name's right-hand edge: widths are measured in whole
   pixels, and a script's last stroke can overhang what it measures. */
export const SLACK = 2

/* room: the width the whole lockup may take.
   mark: what the mark costs — its width and the gap after it.
   name: the name's width at full size.

   Answers { scale, mark }: the fraction of full size to set the name at, in
   whole hundredths and never above 1, and whether the mark is drawn. Scale
   stops at MIN_SCALE even when that still does not fit, which is a row with
   no room for a name at any size anybody could read. */
export function fitLockup({ room, mark, name }) {
  // Not laid out yet, or hidden: nothing to fit, so draw it whole.
  if (!(room > 0) || !(name > 0)) return { scale: 1, mark: true }

  const beside = scaleFor(room - mark, name)
  if (beside >= MIN_SCALE) return { scale: beside, mark: true }
  return { scale: Math.max(MIN_SCALE, scaleFor(room, name)), mark: false }
}

/* Rounded down, so a fit never rounds its way back into not fitting — and in
   hundredths, so a pixel of measuring noise does not move the name. */
function scaleFor(room, name) {
  return Math.min(1, Math.floor(((room - SLACK) / name) * 100) / 100)
}
