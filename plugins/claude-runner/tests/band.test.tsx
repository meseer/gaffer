import { expect, test } from 'claude-code/testing'
import type { TestBody } from 'claude-code/testing'

import type { Snapshot } from '../types'

const BAND = {
  plugin: 'gaffer-runner',
  component: 'AbovePrompt',
  surface: 'terminal',
  props: {
    hasSurvey: false,
    isCollapsed: false,
    isWorking: false,
    maxRows: 10,
    bodyColumns: 160,
    scroll: { offset: 0, bodyRows: 10 },
    view: {},
  },
} as const

const HEALTHY: Snapshot = {
  measured_at: '2026-12-26T08:00:00Z',
  cached: false,
  volume: '/System/Volumes/Data',
  free_gb: 9.6,
  low_disk_gb: 5,
  current_repo: 'meseer/fistful-api',
  runners: [
    {
      repo: 'meseer/fistful-api',
      name: 'fistful-api-ci',
      status: 'online',
      busy: true,
      queued: 2,
      job: {
        workflow: 'Review',
        name: 'Antigravity',
        pr: 8,
        branch: 'add-gaffer-review',
        url: 'https://github.com/meseer/fistful-api/pull/8',
      },
    },
  ],
  problems: [],
}

const seed = (on: Parameters<TestBody>[1], snapshot: Snapshot | null, error: string | null = null) => {
  on('state.get', (_, e) => ({
    value: { value: e.key === 'snapshot' ? snapshot : error, version: 1 },
  }))
  on('ui.render', ($, e) => {
    const { Box } = $.ui.resolve(e)
    return <Box />
  })
}

type Mounted = { findAll: (q: { type: string; text: RegExp }) => Promise<{ props: Record<string, unknown> }[]> }
const colours = async (ui: Mounted, text: RegExp) =>
  (await ui.findAll({ type: 'Text', text })).map(t => t.props.color)

test('healthy runner draws turquoise row with clickable PR link and no warning', async ($, on) => {
  seed(on, HEALTHY)
  const ui = await $.ui.mount(BAND)

  expect(await ui.find({ type: 'Text', text: /⚠/ })).toBeUndefined()
  const link = await ui.find({ type: 'Link' })
  expect(link?.text).toContain('PR #8')
  expect(link?.props.href).toBe('https://github.com/meseer/fistful-api/pull/8')
  expect(await colours(ui, /^runner: fistful-api-ci busy/)).toContain('#40E0D0')
  await ui.unmount()
})

test('under 5G free warns in warning colour', async ($, on) => {
  seed(on, {
    ...HEALTHY,
    free_gb: 4.2,
    problems: [{ severity: 'warning', kind: 'low_disk', text: 'disk low, 4.2G free' }],
  })
  const ui = await $.ui.mount(BAND)

  expect(await colours(ui, /⚠ runner/)).toContain('warning')
  expect(await colours(ui, /4\.2G free/)).toContain('warning')
  await ui.unmount()
})

test('offline runner warns in error colour', async ($, on) => {
  seed(on, {
    ...HEALTHY,
    runners: [{ ...HEALTHY.runners[0]!, status: 'offline', busy: false, job: null }],
    problems: [{ severity: 'error', kind: 'runner_offline', runner: 'fistful-api-ci', text: 'fistful-api-ci offline' }],
  })
  const ui = await $.ui.mount(BAND)

  expect(await colours(ui, /⚠ runner/)).toContain('error')
  expect(await ui.find({ type: 'Link' })).toBeUndefined()
  await ui.unmount()
})

test('failed poll hides stale reading', async ($, on) => {
  seed(on, HEALTHY, 'gh: HTTP 401')
  const ui = await $.ui.mount(BAND)

  expect(await colours(ui, /status unavailable \(gh: HTTP 401\)/)).toContain('warning')
  expect(await ui.find({ type: 'Text', text: /9G free/ })).toBeUndefined()
  expect(await ui.find({ type: 'Link' })).toBeUndefined()
  await ui.unmount()
})
