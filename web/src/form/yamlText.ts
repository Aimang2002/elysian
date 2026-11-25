import { isMap, isSeq, LineCounter, parse, parseDocument, stringify, type Node } from 'yaml'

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

/**
 * The 1-based line in `text` where the dotted `path` is written, or the
 * nearest existing parent when the path itself is missing. Undefined when
 * the text does not parse.
 */
export function lineOf(text: string, path: string): number | undefined {
  const lc = new LineCounter()
  const doc = parseDocument(text, { lineCounter: lc, keepSourceTokens: false })
  if (doc.errors.length) return undefined
  let node: unknown = doc.contents
  let at: number | undefined = (doc.contents as Node | null)?.range?.[0]
  for (const part of path ? path.split('.') : []) {
    if (isMap(node)) {
      const pair = node.items.find((it) => String((it.key as { value?: unknown })?.value ?? it.key) === part)
      if (!pair) break
      at = (pair.key as Node | null)?.range?.[0] ?? at
      node = pair.value
    } else if (isSeq(node)) {
      const item = node.items[Number(part)] as Node | undefined
      if (!item) break
      at = item.range?.[0] ?? at
      node = item
    } else break
  }
  return at === undefined ? undefined : lc.linePos(at).line
}
