// scripts/demo.sh (SPEC-0022): status and down only ever look at the pids
// the script recorded, and leave a pid alone when it runs something else.
import { execFileSync, spawn } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { afterEach, describe, expect, it } from 'vitest'

const script = fileURLToPath(new URL('../../scripts/demo.sh', import.meta.url))
let dir = ''
let child = null

function checkout() {
  dir = mkdtempSync(join(tmpdir(), 'demo-sh-'))
  mkdirSync(join(dir, 'scripts'))
  mkdirSync(join(dir, '.dev'))
  copyFileSync(script, join(dir, 'scripts/demo.sh'))
}
const run = (cmd) => execFileSync('bash', [join(dir, 'scripts/demo.sh'), cmd], { encoding: 'utf8' })

afterEach(() => {
  child?.kill()
  child = null
  if (dir) rmSync(dir, { recursive: true, force: true })
})

describe('demo.sh', () => {
  it('reports every part as not running in a fresh checkout', () => {
    checkout()
    const out = run('status')
    for (const p of ['fake-docker', 'fake-systemd', 'fake-host', 'fake-notify', 'serve'])
      expect(out).toContain(`${p} not running`)
  })

  it('leaves a recorded pid alone when it runs another program', () => {
    checkout()
    child = spawn('sleep', ['30'])
    writeFileSync(join(dir, '.dev/fake-docker.pid'), `${child.pid}\n`)
    const out = run('down')
    expect(out).toContain(`fake-docker: pid ${child.pid} is not`)
    expect(child.exitCode).toBeNull()
    expect(() => process.kill(child.pid, 0)).not.toThrow()
  })
})
