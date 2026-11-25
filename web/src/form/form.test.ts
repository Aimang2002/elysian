import { describe, expect, it } from 'vitest'

import { getAt, setAt } from './doc'
import { errorFor, fieldErrorMap, unclaimed } from './errors'
import { mergeProviderSchema, props, visible } from './schema'
import { docToYaml, yamlToDoc, YamlParseError } from './yamlText'

describe('document paths', () => {
  it('sets values without touching unknown fields', () => {
    const doc = {
      metadata: { name: 'a' },
      spec: { process: { command: ['x'], future_field: { keep: 1 } }, notify: { x: 1 } },
    }
    const next = setAt(doc, ['spec', 'process', 'command', 1], '--flag')
    expect(getAt(next, ['spec', 'process', 'command'])).toEqual(['x', '--flag'])
    expect(getAt(next, ['spec', 'process', 'future_field'])).toEqual({ keep: 1 })
    expect(getAt(next, ['spec', 'notify'])).toEqual({ x: 1 })
    expect(doc.spec.process.command).toEqual(['x'])
    const removed = setAt(next, ['spec', 'notify'], undefined)
    expect('notify' in (removed.spec as object)).toBe(false)
  })
})

describe('form <-> YAML round trip', () => {
  it('keeps fields the form does not know', () => {
    const doc = {
      apiVersion: 'ops/v1',
      kind: 'Unit',
      metadata: { name: 'svc', title: '服务' },
      spec: {
        provider: 'process',
        enabled: true,
        notify: { channel: 'qq' },
        process: { command: ['a', 'b c'], xyz: [1, 2] },
      },
    }
    const back = yamlToDoc(docToYaml(doc))
    expect(back).toEqual(doc)
    const edited = setAt(back, ['metadata', 'title'], 'new')
    expect(yamlToDoc(docToYaml(edited))).toEqual({ ...doc, metadata: { name: 'svc', title: 'new' } })
  })

  it('reports YAML syntax errors with a line', () => {
    expect(() => yamlToDoc('a: [1,\nb: 2\n')).toThrow(YamlParseError)
    try {
      yamlToDoc('metadata:\n  name: x\n  name: y\n')
    } catch (e) {
      expect((e as YamlParseError).line).toBe(3)
    }
    expect(() => yamlToDoc('- just a list')).toThrow('mapping')
  })
})

describe('schema helpers', () => {
  const unit = {
    properties: {
      metadata: { properties: { name: { type: 'string', 'x-ops-order': 1 } } },
      spec: {
        properties: {
          enabled: { type: 'boolean', 'x-ops-order': 10 },
          health: { type: 'object', 'x-ops-order': 50 },
        },
      },
    },
  }
  const provider = { properties: { process: { type: 'object', title: 'P' } } }

  it('merges provider properties after the generic spec fields', () => {
    const merged = mergeProviderSchema(unit, provider)
    const spec = (merged.properties as Record<string, Record<string, unknown>>).spec!
    expect(props(spec).map(([k]) => k)).toEqual(['enabled', 'health', 'process'])
    expect(props(unit.properties.spec).map(([k]) => k)).toEqual(['enabled', 'health'])
  })

  it('evaluates x-ops-when against the parent value', () => {
    const port = { type: 'integer', 'x-ops-when': { type: ['tcp'] } }
    expect(visible(port, { type: 'tcp' })).toBe(true)
    expect(visible(port, { type: 'http' })).toBe(false)
    expect(visible({ type: 'string', 'x-ops-hidden': true }, {})).toBe(false)
  })
})

describe('field errors', () => {
  it('maps errors to fields, items and leftovers', () => {
    const map = fieldErrorMap([
      { field: 'spec.process.command.0', message: 'bad' },
      {
        field: 'spec.process.comand',
        message: 'unknown field (did you mean "command"?)',
        suggestion: 'command',
      },
      { field: 'metadata.name', message: 'taken' },
    ])
    expect(errorFor(map, 'metadata.name', true)).toBe('taken')
    expect(errorFor(map, 'spec.process.command', true)).toBe('bad')
    expect(errorFor(map, 'spec.process', false)).toBeUndefined()
    expect(unclaimed(map, new Set(['metadata.name', 'spec.process.command']))).toEqual([
      ['spec.process.comand', 'unknown field (did you mean "command"?)'],
    ])
  })
})
