import { parse, stringify } from 'yaml'

import type { UnitDoc } from '@/api/types'

/** Unit document -> YAML text for the editor. */
export function docToYaml(doc: UnitDoc): string {
  return stringify(doc, { indent: 2, lineWidth: 0 })
}

export class YamlParseError extends Error {
  constructor(
    message: string,
    readonly line?: number,
  ) {
    super(message)
  }
}

/** YAML text -> unit document; throws YamlParseError with a line. */
export function yamlToDoc(text: string): UnitDoc {
  let v: unknown
  try {
    v = parse(text, { prettyErrors: true, uniqueKeys: true })
  } catch (e) {
    const err = e as { message?: string; linePos?: { line: number }[] }
    throw new YamlParseError(err.message ?? String(e), err.linePos?.[0]?.line)
  }
  if (typeof v !== 'object' || v === null || Array.isArray(v)) {
    throw new YamlParseError('a unit document must be a mapping')
  }
  return v as UnitDoc
}
