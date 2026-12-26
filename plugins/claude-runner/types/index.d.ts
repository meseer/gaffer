export type ActiveJob = {
  workflow: string
  name: string
  pr: number | null
  branch: string
  started_at?: string
  url?: string
}

export type RunnerStatus = {
  repo: string
  name: string
  label?: string
  daemon_loaded?: boolean
  status: string
  busy: boolean
  queued: number
  job: ActiveJob | null
  error?: string
}

export type Problem = {
  severity: 'error' | 'warning'
  kind: string
  repo?: string
  runner?: string
  text: string
}

export type Snapshot = {
  measured_at: string
  cached: boolean
  volume: string
  free_gb: number
  low_disk_gb: number
  current_repo?: string
  runners: RunnerStatus[]
  problems: Problem[]
}

declare module 'claude-code' {
  interface PluginState {
    'gaffer-runner': { snapshot: Snapshot | null; error: string | null }
  }
}
