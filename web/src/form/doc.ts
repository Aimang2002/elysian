// Path helpers for unit documents edited by the form. Writes return new
// objects and only touch the given path, so fields the form does not know
// stay exactly as they were.
export type Path = (string | number)[]

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

export function getAt(obj: unknown, path: Path): unknown {
  let cur: unknown = obj
  for (const key of path) {
    if (Array.isArray(cur) && typeof key === 'number') cur = cur[key]
    else if (isObject(cur)) cur = cur[String(key)]
    else return undefined
  }
  return cur
}

/** Returns a copy of obj with path set to value (undefined removes it). */
export function setAt<T>(obj: T, path: Path, value: unknown): T {
  if (path.length === 0) return value as T
  const [head, ...rest] = path
  if (typeof head === 'number') {
    const arr = Array.isArray(obj) ? [...obj] : []
    const next = setAt(arr[head], rest, value)
    if (next === undefined && rest.length === 0) arr.splice(head, 1)
    else arr[head] = next
    return arr as T
  }
  const base: Record<string, unknown> = isObject(obj) ? { ...obj } : {}
  const next = setAt(base[head as string], rest, value)
  if (next === undefined) delete base[head as string]
  else base[head as string] = next
  return base as T
}

export function pathKey(path: Path): string {
  return path.join('.')
}

export function clone<T>(v: T): T {
  return v === undefined ? v : (JSON.parse(JSON.stringify(v)) as T)
}
