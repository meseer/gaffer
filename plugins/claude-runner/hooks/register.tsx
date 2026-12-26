import { atom, read, update } from 'claude-code'
import type { EngineInterface, Register } from 'claude-code'

import type { Problem, RunnerStatus, Snapshot } from '../types'

const POLL_MS = 30_000
const GAFFER_BIN = 'gaffer'

const snapshot = atom({ plugin: 'gaffer-runner', key: 'snapshot' } as const, null)
const error = atom({ plugin: 'gaffer-runner', key: 'error' } as const, null)

function pickPrimary(s: Snapshot): RunnerStatus | null {
  if (s.runners.length === 0) return null
  if (s.current_repo) {
    const match = s.runners.find(r => r.repo.toLowerCase() === s.current_repo!.toLowerCase())
    if (match) return match
  }
  return s.runners.find(r => r.status !== 'online')
    ?? s.runners.find(r => r.busy)
    ?? s.runners[0]
    ?? null
}

function topProblem(s: Snapshot): Problem | null {
  if (!s.problems || s.problems.length === 0) return null
  return s.problems.find(p => p.severity === 'error') ?? s.problems[0] ?? null
}

// Stable identity key for a problem: ignores dynamic text (such as free GB or error strings)
// so fluctuating disk space doesn't repeatedly toast, while a second offline runner does.
export const problemKey = (p: Problem) => `${p.kind}:${p.repo ?? ''}:${p.runner ?? ''}`

export function diffProblemToasts(prevKeys: Set<string>, problems: Problem[]): { nextKeys: Set<string>; toasts: string[] } {
  const nextKeys = new Set<string>()
  const toasts: string[] = []
  for (const p of problems || []) {
    const k = problemKey(p)
    nextKeys.add(k)
    if (!prevKeys.has(k)) {
      toasts.push(`CI runner: ${p.text}`)
    }
  }
  return { nextKeys, toasts }
}

const minutes = (since: string) => `${Math.max(0, Math.round((Date.now() - Date.parse(since)) / 60_000))}m`

let inFlight = false
let seenProblems = new Set<string>()

async function poll($: EngineInterface) {
  if (inFlight) return
  inFlight = true
  try {
    const ran = await $.process.run([GAFFER_BIN, 'runner', 'status', '--json'], { timeoutMs: 25_000 })
    if (ran.exitCode !== 0) {
      throw new Error(ran.stderr.trim().split('\n').pop() || `exit ${ran.exitCode}`)
    }
    const next: Snapshot = JSON.parse(ran.stdout)
    await update($, snapshot, () => next)
    if ((await read($, error)) !== null) await update($, error, () => null)

    const { nextKeys, toasts } = diffProblemToasts(seenProblems, next.problems || [])
    for (const msg of toasts) {
      $.ui.toast(msg)
    }
    seenProblems = nextKeys
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err)
    await update($, error, () => msg.slice(0, 80))
  } finally {
    inFlight = false
  }
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    if (!e.isInteractive) return next(e)
    $.ui.status(undefined)
    void poll($)
    $.clock.every(POLL_MS, () => poll($))
    return next(e)
  })

  on('ui.render', { component: 'AbovePrompt' }, async ($, e, next) => {
    if (e.props.hasSurvey) return next(e)
    const s = await read($, snapshot)
    const failed = await read($, error)
    if (s === null && failed === null) return next(e)

    const { Box, Text, Link } = $.ui.resolve(e)
    const below = await next(e)

    if (s === null || failed !== null) {
      const row = <Text color="warning" wrap="truncate-end">⚠ runner: status unavailable ({failed})</Text>
      return below ? <Box flexDirection="column">{row}{below}</Box> : row
    }

    const wrong = topProblem(s)
    const primary = pickPrimary(s)
    const lowDisk = s.free_gb < s.low_disk_gb
    const freeLabel = lowDisk ? `${s.free_gb.toFixed(1)}G free` : `${Math.floor(s.free_gb)}G free`

    if (!primary) {
      const row = (
        <Text wrap="truncate-end" color={wrong ? undefined : '#40E0D0'}>
          <Text color={wrong?.severity} bold={wrong !== null}>{wrong ? '⚠ ' : ''}runner: none registered</Text>
          <Text dimColor> · </Text>
          <Text color={lowDisk ? 'warning' : undefined} dimColor={!lowDisk}>{freeLabel}</Text>
        </Text>
      )
      return below ? <Box flexDirection="column">{row}{below}</Box> : row
    }

    if (primary.status === 'error') {
      const row = (
        <Text color="warning" wrap="truncate-end">
          ⚠ runner: status unavailable ({primary.error || 'poll failed'})
        </Text>
      )
      return below ? <Box flexDirection="column">{row}{below}</Box> : row
    }

    const others = s.runners.filter(r => !(r.repo === primary.repo && r.name === primary.name))
    const otherOffline = others.filter(r => r.status !== 'online')
    const otherBusy = others.filter(r => r.status === 'online' && r.busy)
    const otherIdle = others.filter(r => r.status === 'online' && !r.busy)

    let otherNote = ''
    if (otherOffline.length > 0) {
      otherNote = ` · ${otherOffline.length} other offline (${otherOffline.map(r => r.name).join(', ')})`
    } else if (otherBusy.length > 0) {
      const items = otherBusy.map(r => (r.job?.pr != null ? `${r.name} #${r.job.pr}` : r.name))
      otherNote = ` · +${otherBusy.length} busy (${items.join(', ')})`
    } else if (otherIdle.length > 0) {
      otherNote = ` · +${otherIdle.length} idle`
    }

    const stateLabel = primary.status === 'online' ? (primary.busy ? 'busy' : 'idle') : primary.status
    const prUrl = primary.job?.url || (primary.job?.pr != null ? `https://github.com/${primary.repo}/pull/${primary.job.pr}` : null)

    const row = (
      <Text wrap="truncate-end" color={wrong ? undefined : '#40E0D0'}>
        <Text color={wrong?.severity} bold={wrong !== null}>{wrong ? '⚠ ' : ''}runner: {primary.name} </Text>
        {primary.status === 'online' ? stateLabel : <Text color="error">{stateLabel}</Text>}
        {primary.job ? (
          <Text>
            {' · '}{primary.job.workflow} {primary.job.name} (
            {primary.job.pr !== null && prUrl
              ? <Link href={prUrl}>PR #{primary.job.pr}</Link>
              : primary.job.branch}
            {primary.job.started_at ? `, ${minutes(primary.job.started_at)}` : ''})
          </Text>
        ) : null}
        {otherNote ? (
          <Text color={otherOffline.length > 0 ? 'error' : undefined} dimColor={otherOffline.length === 0}>
            {otherNote}
          </Text>
        ) : null}
        <Text dimColor> · {primary.queued} queued · </Text>
        <Text color={lowDisk ? 'warning' : undefined} dimColor={!lowDisk}>{freeLabel}</Text>
      </Text>
    )

    return below ? <Box flexDirection="column">{row}{below}</Box> : row
  })
}
