// SPEC-0009: the refresh rates, the live range's start and the current
// values of a sample.
import { describe, expect, it } from 'vitest'

import type { HostSeriesResult, HostSnapshot } from '@/api/types'

import { REFRESH_RATES, intervalMs, isRefreshRate, overlaySnapshot, rateParam, rateText, tail } from './host'

const t = (key: string, named: Record<string, unknown>) => `${key}:${String(named.n)}`

describe('refresh rates', () => {
  it('has the nine presets from 100 ms to 1 minute, 5 s in the middle', () => {
    expect(REFRESH_RATES).toEqual([100, 250, 500, 1000, 2000, 5000, 10000, 30000, 60000])
    expect(isRefreshRate(250)).toBe(true)
    expect(isRefreshRate(300)).toBe(false)
  })
  it('writes host_interval and reads the API intervals', () => {
    expect(REFRESH_RATES.map(rateParam)).toEqual([
      '100ms',
      '250ms',
      '500ms',
      '1s',
      '2s',
      '5s',
      '10s',
      '30s',
      '1m',
    ])
    expect(intervalMs('5s')).toBe(5000)
    expect(intervalMs('1m0s')).toBe(60000)
    expect(intervalMs('250ms')).toBe(250)
    expect(intervalMs('nonsense')).toBeNull()
    expect(intervalMs(undefined)).toBeNull()
  })
  it('names a rate', () => {
    expect(rateText(t, 100)).toBe('resources.rate.ms:100')
    expect(rateText(t, 2000)).toBe('resources.rate.s:2')
    expect(rateText(t, 60000)).toBe('resources.rate.min:1')
  })
})

describe('tail', () => {
  it('keeps the points of the last window', () => {
    const r: HostSeriesResult = {
      range: '1h',
      interval: '5s',
      from: '',
      to: '',
      times: [0, 100, 200, 290, 300],
      series: [
        {
          key: 'cpu.total',
          metric: 'cpu.total',
          unit: 'percent',
          kind: 'rate',
          interval: '5s',
          values: [1, 2, 3, 4, 5],
        },
      ],
    }
    const out = tail(r, 120)
    expect(out.times).toEqual([200, 290, 300])
    expect(out.series[0]!.values).toEqual([3, 4, 5])
    expect(tail(out, 120)).toBe(out)
  })
})

describe('overlaySnapshot', () => {
  const snap = {
    supported: true,
    interval: '5s',
    time: '2026-12-03T10:00:00Z',
    capabilities: {
      gpu: true,
      battery: false,
      ac: false,
      temperatures: true,
      memory_pressure: false,
      swap: true,
    },
    cpu: { cores: 2, total_percent: 10, per_core_percent: [10, 10], load: { one: 1, five: 1, fifteen: 1 } },
    memory: {
      total_bytes: 100,
      available_bytes: 50,
      used_bytes: 50,
      cached_bytes: 10,
      swap_total_bytes: 10,
      swap_used_bytes: 1,
    },
    disks: [],
    disk_io: [{ device: 'sda', read_bytes_per_second: 1 }],
    network: [{ interface: 'eth0', rx_bytes_per_second: 1, tx_bytes_per_second: 1 }],
    temperatures: [{ sensor: 'coretemp', celsius: 50 }],
    power: { batteries: [] },
    gpu_detected: true,
    gpus: [
      { id: 'nvidia0', vendor: 'nvidia', name: 'GTX', state: 'ok', utilization_percent: 1 },
      { id: 'card1', vendor: 'intel', name: 'Intel', state: 'no_metrics' },
    ],
    sampler: { state: 'ok', last_duration_ms: 1, samples: 1, errors: [] },
    live: { running: true, subscribers: 1, last_duration_ms: 0.2, samples: 10 },
  } as HostSnapshot

  it('lays the sample over the snapshot', () => {
    const out = overlaySnapshot(snap, 1764756001.5, {
      'cpu.total': 42,
      'cpu.core{0}': 40,
      'cpu.core{1}': 44,
      'load.1': 2,
      'load.5': 3,
      'load.15': 4,
      'mem.total': 100,
      'mem.used': 70,
      'mem.available': 30,
      'net.rx{eth0}': 500,
      'diskio.write{sda}': 9,
      'temp{coretemp}': 61,
      'gpu.util{nvidia0}': 99,
    })
    expect(out.time).toBe(new Date(1764756001500).toISOString())
    expect(out.cpu!.total_percent).toBe(42)
    expect(out.cpu!.per_core_percent).toEqual([40, 44])
    expect(out.cpu!.load).toEqual({ one: 2, five: 3, fifteen: 4 })
    expect(out.memory!.used_bytes).toBe(70)
    expect(out.memory!.cached_bytes).toBe(10)
    expect(out.network[0]).toEqual({ interface: 'eth0', rx_bytes_per_second: 500, tx_bytes_per_second: 1 })
    expect(out.disk_io[0]!.write_bytes_per_second).toBe(9)
    expect(out.temperatures[0]!.celsius).toBe(61)
    expect(out.gpus[0]!.utilization_percent).toBe(99)
    expect(out.gpus[1]).toBe(snap.gpus[1])
    // The snapshot itself is not changed.
    expect(snap.cpu!.total_percent).toBe(10)
  })
  it('keeps what the sample does not have (rates on the first sample)', () => {
    const out = overlaySnapshot(snap, 1764756001, { 'mem.total': 100 })
    expect(out.cpu!.total_percent).toBe(10)
    expect(out.cpu!.per_core_percent).toEqual([10, 10])
    expect(out.memory!.used_bytes).toBe(50)
  })
})
