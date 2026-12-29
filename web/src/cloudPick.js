/* Picking many clouds in one gesture.

   A selection is an ordered list of account ids, and the order is not
   decoration: shard 1 goes to the first, shard 2 to the second. So a bulk pick
   keeps what was already chosen where it was and adds the rest behind it, in
   the order the rows are drawn — picking everything never renumbers a cloud
   somebody had already picked.

   Both answers are a whole new selection rather than a change to one, and both
   stop at `cap`, the widest a file may go. */

/* Whether a cloud is somewhere a shard could be sent right now. Reachable is
   the whole of it: an account that is not answering cannot take a part, and
   one that is short of room still can until the server says otherwise. */
export function isAvailable(provider) {
  return Boolean(provider?.online)
}

/* Every connected cloud. */
export function pickAll(providers, selected = [], cap = Infinity) {
  return pick(providers, selected, cap, () => true)
}

/* Every cloud that is answering — and only those, so one picked earlier that
   has since gone dark is dropped rather than carried along. */
export function pickAvailable(providers, selected = [], cap = Infinity) {
  return pick(providers, selected, cap, isAvailable)
}

/* Whether two selections name the same clouds in the same order, which is what
   says a bulk pick would change nothing. */
export function samePick(a = [], b = []) {
  return a.length === b.length && a.every((id, i) => id === b[i])
}

function pick(providers, selected, cap, wanted) {
  const eligible = (providers || []).filter(wanted).map((p) => p.id)
  const allowed = new Set(eligible)
  const kept = [...new Set(selected || [])].filter((id) => allowed.has(id))
  const held = new Set(kept)
  const limit = Math.max(0, cap)
  return [...kept, ...eligible.filter((id) => !held.has(id))].slice(0, limit)
}
