// Fails when src/api/schema.d.ts differs from what openapi-typescript
// generates from ../api/openapi.yaml (run `pnpm gen` to update it).
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('..', import.meta.url))
const cache = `${root}node_modules/.cache`
mkdirSync(cache, { recursive: true })
const fresh = `${cache}/schema.check.d.ts`
execFileSync(`${root}node_modules/.bin/openapi-typescript`, ['../api/openapi.yaml', '-o', fresh], {
  cwd: root,
  stdio: ['ignore', 'ignore', 'inherit'],
})
const norm = (s) => s.replace(/\r\n/g, '\n').trim()
if (norm(readFileSync(fresh, 'utf8')) !== norm(readFileSync(`${root}src/api/schema.d.ts`, 'utf8'))) {
  console.error('src/api/schema.d.ts is stale: run `pnpm gen` and commit the result')
  process.exit(1)
}
console.log('generated API types are up to date')
