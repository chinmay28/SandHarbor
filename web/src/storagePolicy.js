/* What the storage-policy dialogs work out that is not drawing: a quota as a
   person types one, a policy in one line, and what a folder's quotas leave
   room for. Kept apart from the components so it can be tested without a
   browser. */

const UNITS = { MB: 2 ** 20, GB: 2 ** 30, TB: 2 ** 40 }

export const QUOTA_UNITS = Object.keys(UNITS)

/* A size, briefly. Its own rather than the theme's so this file imports
   nothing. */
export function sizeLabel(bytes) {
  if (!bytes || bytes <= 0) return '0 B'
  const names = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), names.length - 1)
  return `${parseFloat((bytes / 1024 ** i).toFixed(1))} ${names[i]}`
}

/* The quota a field and its unit name, in bytes: 0 for an empty field, which
   is no quota, and null for something that is not a size. */
export function quotaFromInput(text, unit = 'GB') {
  const trimmed = String(text ?? '').trim()
  if (trimmed === '') return 0
  if (!/^\d+(\.\d+)?$/.test(trimmed)) return null
  const bytes = Math.round(parseFloat(trimmed) * (UNITS[unit] || UNITS.GB))
  return bytes > 0 ? bytes : null
}

/* A stored quota back in the field: the largest unit it is a round-ish number
   of, so 10 GB reads "10 GB" and not "10240 MB". */
export function quotaToInput(bytes) {
  if (!bytes || bytes <= 0) return { value: '', unit: 'GB' }
  for (const unit of ['TB', 'GB', 'MB']) {
    const value = bytes / UNITS[unit]
    if (value >= 1 || unit === 'MB') {
      return { value: String(parseFloat(value.toFixed(2))), unit }
    }
  }
  return { value: '', unit: 'GB' }
}

/* A replication code as the API spells it. */
export function replicaSchemeName(policy) {
  const total = policy?.replica_total_shards || 0
  if (total === 0) return ''
  if (total === 1) return 'whole'
  return `${policy.replica_data_shards}-of-${total}`
}

/* A policy in one line, for a list: only what it actually sets. */
export function policySummary(policy) {
  const parts = []
  const clouds = policy.accounts?.length || 0
  if (clouds > 0) {
    parts.push(`${clouds} cloud${clouds === 1 ? '' : 's'}${policy.scheme ? `, ${policy.scheme}` : ''}`)
  }
  if (policy.replicate === true) {
    const own = policy.replica_accounts?.length || 0
    parts.push(own > 0
      ? `replicated to ${own} cloud${own === 1 ? '' : 's'} of its own`
      : 'replicated')
  } else if (policy.replicate === false) {
    parts.push('not replicated')
  } else if (policy.replica_accounts?.length) {
    parts.push(`replicas on ${policy.replica_accounts.length} cloud${policy.replica_accounts.length === 1 ? '' : 's'} of its own`)
  }
  if (policy.quota_bytes > 0) parts.push(`${sizeLabel(policy.quota_bytes)} quota`)
  return parts.length ? parts.join(' · ') : 'Sets nothing yet'
}

/* What the settings line says on the right. */
export function policiesStatusLine(policies) {
  if (!policies) return '…'
  if (policies.length === 0) return 'None'
  const folders = policies.reduce((n, p) => n + (p.folders?.length || 0), 0)
  return `${policies.length} · on ${folders} folder${folders === 1 ? '' : 's'}`
}

/* The policy a folder has been given itself, from the list of policies. */
export function assignedTo(policies, path) {
  return (policies || []).find((p) => (p.folders || []).some((f) => f.dir === path)) || null
}

/* The quota with the least room left, of the ones standing over a folder. */
export function tightestQuota(standing) {
  let tightest = null
  for (const q of standing?.quotas || []) {
    const free = Math.max(0, q.limit - q.used)
    if (!tightest || free < tightest.free) tightest = { ...q, free }
  }
  return tightest
}

/* Why an upload of this many bytes will be refused here, or null when it
   fits. The server is what refuses; this only says so before the bytes are
   sent. */
export function quotaShortfall(standing, bytes) {
  const tightest = tightestQuota(standing)
  if (!tightest || bytes <= tightest.free) return null
  return `${tightest.dir} is limited to ${sizeLabel(tightest.limit)} by its storage policy `
    + `“${tightest.policy}” and has ${sizeLabel(tightest.free)} left, so ${sizeLabel(bytes)} will not fit.`
}

/* A quota the folder at `path` could not be given, because one enclosing it
   is smaller: the same rule the server holds, said before the save. */
export function quotaOverParent(standingAbove, quotaBytes) {
  if (!quotaBytes) return null
  for (const q of standingAbove?.quotas || []) {
    if (quotaBytes > q.limit) {
      return `${q.dir} is limited to ${sizeLabel(q.limit)} by “${q.policy}”, and a folder inside it cannot be allowed more.`
    }
  }
  return null
}

/* How one line of an enforcement precheck is drawn: its mark and its tone.
   "todo" is what enforcing will do, "auto" what happens without it, and
   "blocked" what cannot happen as things stand. */
export function enforceMark(state) {
  return {
    ok: { glyph: '✓', tone: 'success' },
    todo: { glyph: '→', tone: 'accent' },
    auto: { glyph: '↻', tone: 'info' },
    blocked: { glyph: '✗', tone: 'error' },
  }[state] || { glyph: '·', tone: 'info' }
}

const ENFORCE_PARTS = { clouds: 'Default clouds', replication: 'Replication', quota: 'Quota' }

/* A part of a policy, as a heading. */
export function enforcePartName(part) {
  return ENFORCE_PARTS[part] || part
}

/* The precheck's verdict in one banner: whether the button is live, and when
   it is not, why — as a refusal when something stands in the way and as plain
   news when everything is already in line. Null while there is something to
   do and nothing to say about it. */
export function enforceVerdict(precheck) {
  if (!precheck) return null
  const blocked = (precheck.checks || []).filter((c) => c.state === 'blocked')
  if (precheck.possible) {
    /* It can go ahead, but a part of the policy will still not hold after:
       said, so "enforced" is not read as more than it is. */
    return blocked.length > 0
      ? { tone: 'warn', text: `This can go ahead, but not everything will be in line after: ${blocked[0].detail}` }
      : null
  }
  return {
    tone: precheck.blocked ? 'error' : 'success',
    text: precheck.reason || 'There is nothing to enforce.',
  }
}

/* The background job enforcing the policy on a folder, if one is going: the
   run among the machine's moves that names this folder and is not done. */
export function enforcingRun(runs, dir) {
  return (runs || []).find((run) => run.enforcing === dir && !run.done) || null
}

/* How far a run has got, 0 to 1, by the bytes it said it would copy. Null
   before it has said. */
export function runFraction(run) {
  const total = run?.at?.total || 0
  if (total <= 0) return null
  return Math.min(1, (run.at.bytes || 0) / total)
}

/* What an enforcement came to, in a sentence and a tone: what was moved,
   what replicas were made, and what could not be done. Cancelled is an
   outcome, not a failure — everything it finished is kept. */
export function enforcementOutcome(run) {
  if (run.error) {
    return { tone: 'error', text: `Enforcing stopped: ${run.error} Everything that finished is kept; enforce again to do the rest.` }
  }
  const report = run.report || {}
  const replicas = report.replicas || {}
  const done = []
  const moved = (report.relocated || 0)
  if (moved > 0) {
    done.push(`moved ${moved} file${moved === 1 ? '' : 's'} onto the policy's clouds${report.bytes ? ` (${sizeLabel(report.bytes)})` : ''}`)
  }
  if (replicas.made > 0) done.push(`made ${replicas.made} replica${replicas.made === 1 ? '' : 's'}`)
  if (replicas.topped_up > 0) done.push(`topped up ${replicas.topped_up} replica${replicas.topped_up === 1 ? '' : 's'}`)

  const stuck = (report.partial || 0) + (report.failed || 0) + (report.deferred || 0) + (replicas.failed || 0)
  let text = done.length ? `${done.join(', ')}.` : 'Nothing was changed.'
  text = text[0].toUpperCase() + text.slice(1)
  if (run.cancelled) text = `Cancelled. ${text} Enforce again to do the rest.`
  if (stuck > 0) text += ` ${stuck} file${stuck === 1 ? '' : 's'} could not be finished — nothing was lost, try again.`
  if (replicas.short > 0) {
    text += ` ${replicas.short} replica${replicas.short === 1 ? ' is' : 's are'} a shard short and will be topped up when the cloud takes it.`
  }
  return { tone: stuck > 0 || run.cancelled ? 'warn' : 'success', text }
}
