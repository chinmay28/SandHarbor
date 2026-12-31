import React, { useEffect, useMemo, useRef, useState } from 'react'
import { COLORS, FONT, KIND_ICONS, accountColor, formatBytes } from '../theme'
import { api } from '../api'
import { useIsMobile } from '../hooks'
import { Banner, Button, ConfirmDialog, Input, Modal, Spinner } from './ui'
import {
  CloudChoice, FinishedRelocation, MIN_DATA, RelocationRunCard, ThresholdChoice, defaultSchemeFor, parseScheme,
  schemeFor, schemeName, usableCut,
} from './CloudSelect'
import {
  QUOTA_UNITS, assignedTo, enforceMark, enforcePartName, enforceVerdict, enforcingRun, policySummary,
  quotaFromInput, quotaToInput, runFraction,
} from '../storagePolicy'

/* Storage policies.

   A policy is a named set of answers about where a folder's files are kept:
   the clouds an upload goes to when it names none, whether the folder is
   replicated and to which clouds, and how much it may hold. It is made here,
   once, and given to folders from their own menu — so "photos go to these
   three and get a second copy on the NAS, capped at 200 GB" is said in one
   place and holds for every folder that wears it.

   The vault honours it, not this page: a file that arrives over WebDAV or
   from the command line lands exactly where one dropped on the browser does.

   A folder follows the nearest policy at or above it. Quotas are the
   exception — every quota up the tree holds, the tightest one binding — and
   a folder's quota may not be larger than one that encloses it.

   What is already in a folder when it is given a policy stays where it was:
   default clouds are for files stored from then on. "Enforce now", beside
   each folder a policy is on, is what brings those files round — after a
   precheck that says what would move and which replicas would be made, or
   why nothing can. What is already in place is left alone.

   Enforcing is a background job on the machine. While one is going its
   folder's line shows how far it has got and offers to cancel it, whether
   or not the dialog that started it is still open.

   What lives here: the settings dialog with its editor, the precheck-and-
   enforce dialog, and the dialog a folder's menu opens to give it a policy. */

const label = {
  fontFamily: FONT.mono, fontSize: '10px', fontWeight: 600, letterSpacing: '1.5px',
  textTransform: 'uppercase', color: COLORS.textMuted, margin: '18px 0 8px',
}

const prose = {
  margin: '0 0 8px', fontFamily: FONT.sans, fontSize: '12px', color: COLORS.textMuted, lineHeight: 1.55,
}

const field = {
  background: COLORS.bg, border: `1px solid ${COLORS.borderBright}`, borderRadius: '4px',
  padding: '6px 8px', color: COLORS.text, fontFamily: FONT.mono, fontSize: '11.5px', outline: 'none',
  minWidth: 0,
}

/* The settings dialog: every policy in a line, where it is used and how full
   it is, and the way into the editor. */
export function StoragePolicySettings({ providers, zIndex, onClose, onChanged }) {
  const [policies, setPolicies] = useState(null)
  const [error, setError] = useState(null)
  // null, 'new', or the policy being edited.
  const [editing, setEditing] = useState(null)
  // null, or { policy, dir }: the folder whose policy is being enforced.
  const [enforcing, setEnforcing] = useState(null)

  const load = () => api.storagePolicies()
    .then((resp) => setPolicies(resp.policies || []))
    .catch((err) => setError(err.message))
  useEffect(() => { load() }, [])

  const changed = () => { load(); onChanged?.() }

  /* The enforcement jobs going on the machine, so each folder's line can
     show its own: every second while one is, every five when none is. A job
     that has just finished changed what the lines say, so they are read
     again. */
  const [runs, setRuns] = useState([])
  const going = runs.some((run) => run.enforcing && !run.done)
  const wasGoing = useRef(false)
  useEffect(() => {
    let live = true
    const ask = () => api.relocations()
      .then((resp) => { if (live) setRuns(resp.runs || []) })
      .catch(() => {}) // a failed poll says nothing about the job
    ask()
    const timer = setInterval(ask, going ? 1000 : 5000)
    return () => { live = false; clearInterval(timer) }
  }, [going])
  useEffect(() => {
    if (wasGoing.current && !going) changed()
    wasGoing.current = going
  }, [going]) // eslint-disable-line react-hooks/exhaustive-deps

  const cancel = async (run) => {
    try {
      const resp = await api.stopRelocation(run.id)
      setRuns(resp.runs || [])
    } catch (err) {
      setError(err.message)
    }
  }

  return (
    <Modal
      title="Storage policies"
      subtitle="Named rules for where a folder's files go, whether they are replicated, and how much it may hold"
      onClose={onClose}
      width={560}
      zIndex={zIndex}
    >
      {error && <Banner tone="error">{error}</Banner>}
      {!policies && !error && (
        <div style={{ padding: '24px', textAlign: 'center' }}><Spinner size={18} /></div>
      )}

      {policies && policies.length === 0 && (
        <p style={{ ...prose, margin: '4px 0 14px' }}>
          No policies yet. Make one here, then give it to a folder from the folder's menu
          — <strong>Storage policy</strong>. Everything under that folder follows it, whichever way
          the files arrive: the browser, the command line or a mounted drive.
        </p>
      )}

      {policies && policies.length > 0 && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '8px', marginBottom: '14px' }}>
          {policies.map((policy) => (
            <PolicyLine
              key={policy.id}
              policy={policy}
              onClick={() => setEditing(policy)}
              runs={runs}
              onEnforce={(dir) => setEnforcing({ policy, dir })}
              onCancel={cancel}
            />
          ))}
        </div>
      )}

      <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end' }}>
        <Button type="button" variant="ghost" onClick={onClose}>Close</Button>
        <Button type="button" variant="primary" onClick={() => setEditing('new')} disabled={!policies}>
          + New policy
        </Button>
      </div>

      {editing && (
        <PolicyEditor
          policy={editing === 'new' ? null : editing}
          providers={providers}
          zIndex={(zIndex || 100) + 10}
          onClose={() => setEditing(null)}
          onChanged={changed}
        />
      )}

      {enforcing && (
        <EnforceDialog
          policy={enforcing.policy}
          dir={enforcing.dir}
          zIndex={(zIndex || 100) + 10}
          onClose={() => setEnforcing(null)}
          onChanged={changed}
          // Known here the moment it starts, not at the next slow poll, so
          // the folder's line has its Cancel as soon as this closes.
          onStarted={(run) => setRuns((current) => [...current.filter((r) => r.id !== run.id), run])}
        />
      )}
    </Modal>
  )
}

/* One policy in the list: its name and what it sets, which open the editor,
   and under them the folders wearing it — each with how full it is against
   the quota and the button that enforces the policy there. A card rather than
   one big button, because a button cannot hold another. */
function PolicyLine({ policy, runs, onClick, onEnforce, onCancel }) {
  const [hover, setHover] = useState(false)
  const folders = policy.folders || []

  return (
    <div style={{
      borderRadius: '8px',
      background: hover ? COLORS.surfaceHover : COLORS.surfaceRaised,
      border: `1px solid ${hover ? COLORS.borderBright : COLORS.border}`,
    }}>
      <button
        type="button"
        onClick={onClick}
        aria-label={`Edit ${policy.name}`}
        onPointerEnter={(e) => { if (e.pointerType === 'mouse') setHover(true) }}
        onPointerLeave={() => setHover(false)}
        style={{
          display: 'block', width: '100%', textAlign: 'left', cursor: 'pointer',
          padding: '10px 12px', minHeight: '56px', background: 'transparent', border: 'none',
        }}
      >
        <span style={{ display: 'flex', alignItems: 'baseline', gap: '10px' }}>
          <span style={{
            fontFamily: FONT.mono, fontSize: '12px', fontWeight: 600, color: COLORS.text,
            flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap',
          }}>{policy.name}</span>
          <span aria-hidden="true" style={{ color: COLORS.textMuted, fontFamily: FONT.mono, fontSize: '10.5px' }}>›</span>
        </span>
        <span style={{
          display: 'block', marginTop: '3px', fontFamily: FONT.sans, fontSize: '11px',
          lineHeight: 1.45, color: COLORS.textMuted,
        }}>{policySummary(policy)}</span>

        {folders.length === 0 && (
          <span style={{ display: 'block', marginTop: '6px', fontFamily: FONT.mono, fontSize: '10.5px', color: COLORS.textMuted }}>
            On no folder yet
          </span>
        )}
      </button>

      {folders.map((f) => {
        const run = enforcingRun(runs, f.dir)
        const fraction = runFraction(run)
        return (
          <div key={f.dir} style={{
            display: 'flex', alignItems: 'center', gap: '10px',
            padding: '8px 12px', borderTop: `1px solid ${COLORS.border}`,
          }}>
            <span style={{ flex: 1, minWidth: 0 }}>
              <FolderUse dir={f.dir} used={f.used} limit={policy.quota_bytes || 0} />
              {run && (
                <button
                  type="button"
                  onClick={() => onEnforce(f.dir)}
                  aria-label={`Show the enforcement running on ${f.dir}`}
                  style={{
                    display: 'flex', alignItems: 'center', gap: '6px', marginTop: '6px', padding: 0,
                    background: 'none', border: 'none', cursor: 'pointer',
                    fontFamily: FONT.mono, fontSize: '10.5px', color: COLORS.accentBright,
                  }}
                >
                  <Spinner size={9} />
                  Enforcing{fraction === null ? '…' : ` — ${Math.round(fraction * 100)}%`}
                </button>
              )}
            </span>
            {run ? (
              <Button
                type="button"
                size="sm"
                variant="danger"
                onClick={() => onCancel(run)}
                aria-label={`Cancel enforcing ${policy.name} on ${f.dir}`}
                style={{ flexShrink: 0 }}
              >
                Cancel
              </Button>
            ) : (
              <Button
                type="button"
                size="sm"
                onClick={() => onEnforce(f.dir)}
                aria-label={`Enforce ${policy.name} on ${f.dir} now`}
                style={{ flexShrink: 0 }}
              >
                Enforce now
              </Button>
            )}
          </div>
        )
      })}
    </div>
  )
}

/* "Enforce now": the precheck, then the move.

   The precheck is asked the moment the dialog opens and answers from the
   index alone, so what is on screen before anything is pressed is the whole
   story: one line for each part of the policy — what enforcing will do, what
   happens on its own, what is already in line and what cannot be brought
   round — and, where the button is dead, the reason in a sentence.

   What is in place already is said to be and left alone: a file on the right
   clouds is not copied, a replica that is there is not made again.

   The work is a background job on the machine, not this dialog's: closing
   this loses nothing, opening it again finds the job still going, and Cancel
   stops it with everything it finished kept. */
function EnforceDialog({ policy, dir, zIndex, onClose, onChanged, onStarted }) {
  const [precheck, setPrecheck] = useState(null)
  const [error, setError] = useState(null)
  const [busy, setBusy] = useState(false)
  const [run, setRun] = useState(null)
  const runID = useRef(null)

  const ask = () => api.storagePolicyPrecheck(dir)
    .then((resp) => { setPrecheck(resp); setError(null) })
    .catch((err) => setError(err.message))
  useEffect(() => { ask() }, [dir]) // eslint-disable-line react-hooks/exhaustive-deps

  /* A job already enforcing this folder — started here earlier, or from
     another page — is picked up rather than started twice, and one that has
     finished since still says what it came to. */
  useEffect(() => {
    let live = true
    api.relocations()
      .then((resp) => {
        // Failing one in flight, the last one's outcome, until it is dismissed.
        const going = enforcingRun(resp.runs, dir)
          || (resp.runs || []).filter((r) => r.enforcing === dir).pop()
        if (live && going && !runID.current) {
          runID.current = going.id
          setRun(going)
        }
      })
      .catch(() => {})
    return () => { live = false }
  }, [dir])

  /* The job, read once a second while it goes. */
  const running = !!run && !run.done
  useEffect(() => {
    if (!running) return undefined
    let live = true
    const timer = setInterval(async () => {
      try {
        const resp = await api.relocations()
        const mine = (resp.runs || []).find((r) => r.id === runID.current)
        if (!live) return
        if (!mine) {
          // Dismissed from somewhere else: there is nothing left to show.
          runID.current = null
          setRun(null)
          ask()
          return
        }
        setRun(mine)
        if (mine.done) {
          // What is left to do is a new question, usually answered "nothing".
          ask()
          onChanged?.()
        }
      } catch {
        // A poll that failed says nothing about the move. Leave the bar up.
      }
    }, 1000)
    return () => { live = false; clearInterval(timer) }
  }, [running]) // eslint-disable-line react-hooks/exhaustive-deps

  const enforce = async () => {
    setBusy(true)
    setError(null)
    try {
      const resp = await api.enforceStoragePolicy(dir)
      runID.current = resp.run?.id || null
      setRun(resp.run || null)
      if (resp.run) onStarted?.(resp.run)
    } catch (err) {
      // Refused: the server's reason, and the precheck as it now stands.
      setError(err.message)
      ask()
    } finally {
      setBusy(false)
    }
  }

  const stop = async () => {
    try {
      await api.stopRelocation(run.id)
    } catch (err) {
      setError(err.message)
    }
  }
  const dismiss = () => {
    api.stopRelocation(run.id).catch(() => {})
    runID.current = null
    setRun(null)
  }

  const verdict = enforceVerdict(precheck)
  const tones = { success: COLORS.success, accent: COLORS.accentBright, info: COLORS.info, error: COLORS.error }

  return (
    <Modal
      title={`Enforce “${policy.name}”`}
      subtitle={`${dir} — bring what is already in it into line with the policy, as a background job`}
      onClose={busy ? undefined : onClose}
      width={520}
      zIndex={zIndex}
    >
      {error && <Banner tone="error">{error}</Banner>}

      {run && (run.done
        ? <FinishedRelocation run={run} onDismiss={dismiss} />
        : <RelocationRunCard run={run} onStop={stop} />)}

      {!precheck && !error && (
        <div style={{ padding: '24px', textAlign: 'center' }}><Spinner size={18} /></div>
      )}

      {precheck && (
        <>
          {!running && verdict && <Banner tone={verdict.tone}>{verdict.text}</Banner>}

          <div style={{ ...label, marginTop: '4px' }}>Precheck</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
            {(precheck.checks || []).map((check) => {
              const mark = enforceMark(check.state)
              return (
                <div key={check.part} style={{
                  display: 'flex', gap: '10px', alignItems: 'flex-start',
                  padding: '8px 10px', borderRadius: '6px', background: COLORS.bg,
                  border: `1px solid ${check.state === 'blocked' ? `${COLORS.error}88` : COLORS.border}`,
                }}>
                  <span aria-hidden="true" style={{
                    color: tones[mark.tone], fontFamily: FONT.mono, fontWeight: 700, fontSize: '12px', lineHeight: 1.5,
                  }}>{mark.glyph}</span>
                  <span style={{ minWidth: 0 }}>
                    <span style={{ display: 'block', fontFamily: FONT.mono, fontSize: '11.5px', color: COLORS.text }}>
                      {enforcePartName(check.part)}
                    </span>
                    <span style={{
                      display: 'block', marginTop: '2px', fontFamily: FONT.sans, fontSize: '11.5px',
                      lineHeight: 1.5, color: COLORS.textDim, wordBreak: 'break-word',
                    }}>{check.detail}</span>
                  </span>
                </div>
              )
            })}
          </div>

          {precheck.left_out?.length > 0 && (
            <p style={{ ...prose, margin: '12px 0 0' }}>
              Left out, because {precheck.left_out.length === 1 ? 'it has a policy' : 'they have policies'} of
              {' '}{precheck.left_out.length === 1 ? 'its' : 'their'} own: {precheck.left_out.join(', ')}.
            </p>
          )}

          {precheck.possible && precheck.warnings?.length > 0 && (
            <div style={{ marginTop: '12px' }}>
              <Banner tone="warn">
                {precheck.warnings.map((w, i) => <div key={i}>{w}</div>)}
              </Banner>
            </div>
          )}

          {precheck.possible && !running && (
            <p style={{ ...prose, margin: '12px 0 0' }}>
              Only what is out of place is touched: parts on the wrong cloud are copied, and
              replicas that are missing are made. It runs in the background on the machine, one
              file at a time — this can be closed, and cancelling it keeps everything it finished.
            </p>
          )}
        </>
      )}

      <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', marginTop: '16px' }}>
        <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Close</Button>
        <Button
          type="button"
          variant="primary"
          onClick={enforce}
          disabled={busy || running || !precheck?.possible}
          title={precheck && !precheck.possible ? precheck.reason : undefined}
        >
          {busy || running ? <Spinner size={10} /> : null}{running ? 'Enforcing…' : 'Enforce now'}
        </Button>
      </div>
    </Modal>
  )
}

/* One folder a policy is on: its path, what it holds, and — where the policy
   has a quota — how much of it that is. */
function FolderUse({ dir, used, limit }) {
  const over = limit > 0 && used > limit
  const fraction = limit > 0 ? Math.min(1, used / limit) : 0
  const tone = over ? COLORS.error : fraction > 0.9 ? COLORS.warn : COLORS.accentBright

  return (
    <span style={{ display: 'block', marginTop: '6px' }}>
      <span style={{
        display: 'flex', justifyContent: 'space-between', gap: '10px',
        fontFamily: FONT.mono, fontSize: '10.5px', color: COLORS.textDim,
      }}>
        <span style={{ minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{dir}</span>
        <span style={{ flexShrink: 0, color: over ? COLORS.error : COLORS.textMuted }}>
          {formatBytes(used)}{limit > 0 ? ` of ${formatBytes(limit)}` : ''}
        </span>
      </span>
      {limit > 0 && (
        <span style={{
          display: 'block', height: '4px', marginTop: '4px', borderRadius: '2px',
          background: COLORS.bg, overflow: 'hidden',
        }}>
          <span style={{
            display: 'block', height: '100%', width: `${Math.max(2, fraction * 100)}%`,
            background: tone, borderRadius: '2px',
          }} />
        </span>
      )}
    </span>
  )
}

/* The three answers a policy can give about replication. */
const REPLICATE_CHOICES = [
  { value: null, label: 'Leave as it is', hint: 'The folder\'s own setting, and its parents\', decide' },
  { value: true, label: 'Replicate', hint: 'Every file under the folder gets a second copy' },
  { value: false, label: 'Do not replicate', hint: 'Whatever a folder above says' },
]

/* The editor: a name, and the four things a policy can set, each of which
   may be left alone. */
function PolicyEditor({ policy, providers, zIndex, onClose, onChanged }) {
  const mobile = useIsMobile()
  const connected = (ids) => (ids || []).filter((id) => providers.some((p) => p.id === id))

  const [name, setName] = useState(policy?.name || '')
  const [selected, setSelected] = useState(() => connected(policy?.accounts))
  const [threshold, setThreshold] = useState(() => parseScheme(policy?.scheme)?.data ?? null)
  const [replicate, setReplicate] = useState(policy?.replicate ?? null)
  const [ownClouds, setOwnClouds] = useState(() => connected(policy?.replica_accounts).length > 0)
  const [replicaSelected, setReplicaSelected] = useState(() => connected(policy?.replica_accounts))
  const [replicaThreshold, setReplicaThreshold] = useState(
    () => (policy?.replica_data_shards > 1 ? policy.replica_data_shards : null))
  const [folders, setFolders] = useState({})
  const [vaultReplication, setVaultReplication] = useState(undefined)
  const [quota, setQuota] = useState(() => quotaToInput(policy?.quota_bytes))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)
  const [deleting, setDeleting] = useState(false)

  /* The replica folders the accounts already have, so a cloud the vault's
     replication set up needs nothing typed again; and whether the vault
     replicates at all, since a policy's clouds stand in for the vault's. */
  useEffect(() => {
    let live = true
    api.replicationStatus()
      .then((s) => {
        if (!live) return
        setFolders((prev) => ({ ...(s.folders || {}), ...prev }))
        setVaultReplication(s.policy || null)
      })
      .catch(() => { if (live) setVaultReplication(null) })
    return () => { live = false }
  }, [])

  const scheme = useMemo(() => {
    const suggested = defaultSchemeFor(selected.length)
    if (!suggested) return null
    if (threshold === null) return suggested
    return { data: Math.min(Math.max(threshold, MIN_DATA), selected.length), total: selected.length }
  }, [selected.length, threshold])
  // Only a code the count would not have named by itself is sent, as the
  // vault's own default clouds do.
  const named = scheme && (!schemeFor(scheme.total) || schemeFor(scheme.total).data !== scheme.data)
  const cloudsOK = selected.length === 0 || usableCut(selected.length, scheme)

  const replicaWhole = replicaSelected.length === 1
  const replicaScheme = useMemo(() => {
    if (replicaSelected.length < 2) return null
    const suggested = defaultSchemeFor(replicaSelected.length)
    if (!suggested) return null
    if (replicaThreshold === null) return suggested
    return { data: Math.min(Math.max(replicaThreshold, MIN_DATA), replicaSelected.length), total: replicaSelected.length }
  }, [replicaSelected.length, replicaThreshold])
  const usesOwn = replicate !== false && ownClouds
  const replicaOK = !usesOwn || (
    replicaSelected.length > 0
    && (replicaWhole || usableCut(replicaSelected.length, replicaScheme))
    && replicaSelected.every((id) => (folders[id] || '').trim() !== ''))

  const quotaBytes = quotaFromInput(quota.value, quota.unit)
  const quotaOK = quotaBytes !== null

  const toggleReplica = (id) => setReplicaSelected(
    (prev) => (prev.includes(id) ? prev.filter((s) => s !== id) : [...prev, id]))

  const save = async () => {
    setBusy(true)
    setError(null)
    try {
      await api.saveStoragePolicy(policy?.id || '', {
        name: name.trim(),
        accounts: selected,
        scheme: named ? schemeName(scheme) : '',
        replicate,
        replica_accounts: usesOwn
          ? replicaSelected.map((id) => ({ id, replica_folder: (folders[id] || '').trim() }))
          : [],
        replica_scheme: usesOwn
          ? (replicaWhole ? 'whole' : schemeName(replicaScheme))
          : '',
        quota_bytes: quotaBytes || 0,
      })
      onChanged()
      onClose()
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  const remove = async () => {
    setBusy(true)
    setError(null)
    try {
      await api.deleteStoragePolicy(policy.id)
      onChanged()
      onClose()
    } catch (err) {
      setError(err.message)
      setBusy(false)
      setDeleting(false)
    }
  }

  const onFolders = policy?.folders?.length || 0

  return (
    <Modal
      title={policy ? `Storage policy — ${policy.name}` : 'New storage policy'}
      subtitle={policy
        ? (onFolders > 0
          ? `On ${onFolders} folder${onFolders === 1 ? '' : 's'}. A change holds for all of them.`
          : 'On no folder yet — give it to one from the folder\'s menu.')
        : 'Set only what this policy is for. Whatever it leaves alone follows the vault\'s own settings.'}
      onClose={busy ? undefined : onClose}
      width={560}
      zIndex={zIndex}
    >
      {error && <Banner tone="error">{error}</Banner>}

      <Input
        label="Name"
        id="storage-policy-name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        placeholder="Photos, Archive, Scratch…"
        autoFocus={!policy}
      />

      <div style={{ ...label, marginTop: '4px' }}>Default clouds</div>
      <p style={prose}>
        Where a file put into the folder goes when the upload names no clouds of its own. Tick
        none to leave it to the vault's default.
      </p>
      <CloudChoice providers={providers} selected={selected} onChange={setSelected} cap={providers.length} />
      <ThresholdChoice scheme={scheme} onChange={(next) => setThreshold(next.data)} />
      {!cloudsOK && (
        <div style={{ marginTop: '10px' }}>
          <Banner tone="error">Choose at least two clouds and a code as wide as them, or none at all.</Banner>
        </div>
      )}

      <div style={label}>Replication</div>
      <div role="radiogroup" aria-label="Replication" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
        {REPLICATE_CHOICES.map((choice) => (
          <Choice
            key={String(choice.value)}
            on={replicate === choice.value}
            label={choice.label}
            hint={choice.hint}
            mobile={mobile}
            onSelect={() => setReplicate(choice.value)}
          />
        ))}
      </div>
      {replicate === true && vaultReplication === null && (
        <div style={{ marginTop: '10px' }}>
          <Banner tone="warn">
            Replication is not set up for this vault yet. The policy is remembered either way, and
            the copies start once Vault settings › Replication has clouds, a pace and is not paused.
          </Banner>
        </div>
      )}

      {replicate !== false && (
        <>
          <div style={label}>Replication clouds</div>
          <div role="radiogroup" aria-label="Replication clouds" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
            <Choice
              on={!ownClouds}
              label="The vault's replication clouds"
              hint="Whatever Vault settings › Replication names"
              mobile={mobile}
              onSelect={() => setOwnClouds(false)}
            />
            <Choice
              on={ownClouds}
              label="Clouds of this policy's own"
              hint="Replicas of files under the folder go to these and nowhere else"
              mobile={mobile}
              onSelect={() => setOwnClouds(true)}
            />
          </div>

          {ownClouds && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px', marginTop: '10px' }}>
              {providers.map((p) => {
                const on = replicaSelected.includes(p.id)
                const color = accountColor(p.id)
                return (
                  <div key={p.id}>
                    <button
                      type="button"
                      role="checkbox"
                      aria-checked={on}
                      onClick={() => toggleReplica(p.id)}
                      style={{
                        display: 'flex', alignItems: 'center', gap: '9px', width: '100%',
                        padding: '8px 10px', background: COLORS.bg,
                        border: `1px solid ${on ? color : COLORS.border}`, borderRadius: '6px',
                        cursor: 'pointer', textAlign: 'left', color: COLORS.text,
                        fontFamily: FONT.mono, fontSize: '11.5px', minHeight: mobile ? '44px' : undefined,
                      }}
                    >
                      <span aria-hidden="true" style={{
                        width: '14px', height: '14px', borderRadius: '3px', flexShrink: 0,
                        border: `1px solid ${on ? COLORS.accentBright : COLORS.borderBright}`,
                        background: on ? COLORS.accentBright : 'transparent',
                        color: COLORS.bg, fontSize: '10px', display: 'inline-flex',
                        alignItems: 'center', justifyContent: 'center',
                      }}>{on ? '✓' : ''}</span>
                      <span style={{ width: '12px', height: '12px', borderRadius: '3px', background: color, flexShrink: 0 }} />
                      <span style={{ color: COLORS.textMuted }}>{KIND_ICONS[p.kind] || '☁'}</span>
                      <span style={{ flex: 1, minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{p.name}</span>
                    </button>
                    {on && (
                      <div style={{
                        display: 'grid', gridTemplateColumns: mobile ? '1fr' : 'auto minmax(140px, 1fr)',
                        gap: '8px', alignItems: 'center', margin: '4px 0 2px 24px',
                        padding: '6px 10px', borderLeft: `2px solid ${color}`,
                      }}>
                        <label htmlFor={`policy-replica-folder-${p.id}`} style={{
                          fontFamily: FONT.mono, fontSize: '9px', letterSpacing: '1.2px',
                          textTransform: 'uppercase', color: COLORS.textMuted,
                        }}>Replica folder</label>
                        <input
                          id={`policy-replica-folder-${p.id}`}
                          value={folders[p.id] || ''}
                          placeholder="a folder beside the one its parts are in"
                          onChange={(e) => setFolders((prev) => ({ ...prev, [p.id]: e.target.value }))}
                          style={field}
                        />
                      </div>
                    )}
                  </div>
                )
              })}

              {replicaWhole && (
                <Banner tone="warn">
                  With one cloud the replica is the <strong>entire file</strong>, compressed and
                  encrypted, on that one cloud alone — enough on its own once the key is known.
                  Tick a second cloud and it is cut like everything else.
                </Banner>
              )}
              {replicaSelected.length > 1 && (
                <ThresholdChoice scheme={replicaScheme} onChange={(next) => setReplicaThreshold(next.data)} />
              )}
              {!replicaOK && (
                <Banner tone="error">
                  Tick at least one cloud, give each a replica folder, and choose a code as wide as
                  the clouds ticked.
                </Banner>
              )}
            </div>
          )}
        </>
      )}

      <div style={label}>Quota</div>
      <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
        <span style={{ fontFamily: FONT.mono, fontSize: '11.5px' }}>At most</span>
        <input
          id="storage-policy-quota"
          aria-label="Quota"
          value={quota.value}
          onChange={(e) => setQuota((q) => ({ ...q, value: e.target.value }))}
          placeholder="no limit"
          inputMode="decimal"
          style={{ ...field, width: '90px', borderColor: quotaOK ? COLORS.borderBright : COLORS.error }}
        />
        <select
          aria-label="Quota unit"
          value={quota.unit}
          onChange={(e) => setQuota((q) => ({ ...q, unit: e.target.value }))}
          style={field}
        >
          {QUOTA_UNITS.map((unit) => <option key={unit} value={unit}>{unit}</option>)}
        </select>
        <span style={{ fontFamily: FONT.mono, fontSize: '10.5px', color: COLORS.textMuted }}>
          in the folder and everything under it
        </span>
      </div>
      <p style={{ ...prose, marginTop: '8px' }}>
        Counted in the files' own sizes. An upload or a move that would go past it is refused;
        nothing already there is removed. A folder inside one with a quota is held to both, and
        cannot be given a larger one.
      </p>

      <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', flexWrap: 'wrap', marginTop: '16px' }}>
        {policy && (
          <Button type="button" variant="ghost" onClick={() => setDeleting(true)} disabled={busy} style={{ marginRight: 'auto' }}>
            Delete
          </Button>
        )}
        <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
        <Button
          type="button"
          variant="primary"
          onClick={save}
          disabled={busy || name.trim() === '' || !cloudsOK || !replicaOK || !quotaOK}
        >
          {busy ? <Spinner size={10} /> : null}Save
        </Button>
      </div>

      {deleting && (
        <ConfirmDialog
          title={`Delete “${policy.name}”?`}
          confirmLabel="Delete policy"
          busy={busy}
          zIndex={(zIndex || 100) + 10}
          onConfirm={remove}
          onClose={() => setDeleting(false)}
        >
          {onFolders > 0
            ? `It is taken off the ${onFolders} folder${onFolders === 1 ? '' : 's'} it is on, which go back to following whatever is above them. No file is touched.`
            : 'No folder has it, and no file is touched.'}
        </ConfirmDialog>
      )}
    </Modal>
  )
}

/* One of a few answers of which exactly one holds. */
function Choice({ on, label: text, hint, mobile, onSelect }) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={on}
      onClick={onSelect}
      style={{
        display: 'flex', alignItems: 'center', gap: '10px', width: '100%', textAlign: 'left',
        padding: '8px 10px', borderRadius: '6px', cursor: 'pointer',
        background: on ? 'rgba(217,119,6,0.10)' : COLORS.bg,
        border: `1px solid ${on ? COLORS.accent : COLORS.border}`,
        minHeight: mobile ? '44px' : undefined,
      }}
    >
      <span aria-hidden="true" style={{
        width: '12px', height: '12px', borderRadius: '50%', flexShrink: 0,
        border: `1px solid ${on ? COLORS.accentBright : COLORS.borderBright}`,
        background: on ? COLORS.accentBright : 'transparent',
        boxShadow: on ? `inset 0 0 0 2px ${COLORS.bg}` : 'none',
      }} />
      <span style={{ display: 'flex', flexDirection: 'column', gap: '2px', minWidth: 0 }}>
        <span style={{ fontFamily: FONT.mono, fontSize: '11.5px', color: COLORS.text }}>{text}</span>
        {hint && (
          <span style={{ fontFamily: FONT.sans, fontSize: '11px', color: COLORS.textMuted, lineHeight: 1.4 }}>{hint}</span>
        )}
      </span>
    </button>
  )
}

/* "Storage policy", from a folder's menu: which policy the folder wears. */
export function FolderPolicyDialog({ path, zIndex, onClose, onChanged }) {
  const mobile = useIsMobile()
  const [policies, setPolicies] = useState(null)
  const [chosen, setChosen] = useState('')
  const [current, setCurrent] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(null)

  useEffect(() => {
    let live = true
    api.storagePolicies()
      .then((resp) => {
        if (!live) return
        const list = resp.policies || []
        const own = assignedTo(list, path)?.id || ''
        setPolicies(list)
        setCurrent(own)
        setChosen(own)
      })
      .catch((err) => { if (live) setError(err.message) })
    return () => { live = false }
  }, [path])

  const save = async () => {
    setBusy(true)
    setError(null)
    try {
      await api.assignStoragePolicy(path, chosen)
      onChanged?.()
      onClose()
    } catch (err) {
      setError(err.message)
      setBusy(false)
    }
  }

  return (
    <Modal
      title="Storage policy"
      subtitle={`${path} — and everything under it, until a folder inside has a policy of its own`}
      onClose={busy ? undefined : onClose}
      width={480}
      zIndex={zIndex}
    >
      {error && <Banner tone="error">{error}</Banner>}
      {!policies && !error && (
        <div style={{ padding: '24px', textAlign: 'center' }}><Spinner size={18} /></div>
      )}

      {policies && policies.length === 0 && (
        <Banner tone="info">
          There are no storage policies yet. Make one in Vault settings › Storage policies, then
          come back here to give it to this folder.
        </Banner>
      )}

      {policies && policies.length > 0 && (
        <div role="radiogroup" aria-label="Storage policy" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
          <Choice
            on={chosen === ''}
            label="No policy of its own"
            hint="Follows the folder above it, and failing that the vault's settings"
            mobile={mobile}
            onSelect={() => setChosen('')}
          />
          {policies.map((policy) => (
            <Choice
              key={policy.id}
              on={chosen === policy.id}
              label={policy.name}
              hint={policySummary(policy)}
              mobile={mobile}
              onSelect={() => setChosen(policy.id)}
            />
          ))}
        </div>
      )}

      {policies && policies.length > 0 && (
        <p style={{ ...prose, margin: '14px 0 0' }}>
          Default clouds are for files stored from now on; what is already here stays where it is
          until the policy is enforced — <strong>Enforce now</strong>, beside the folder in Vault
          settings › Storage policies. Replicas are brought round on their own. A quota removes
          nothing — it refuses what would go past it.
        </p>
      )}

      <div style={{ display: 'flex', gap: '8px', justifyContent: 'flex-end', marginTop: '16px' }}>
        <Button type="button" variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
        <Button
          type="button"
          variant="primary"
          onClick={save}
          disabled={busy || !policies || chosen === current}
        >
          {busy ? <Spinner size={10} /> : null}Save
        </Button>
      </div>
    </Modal>
  )
}
