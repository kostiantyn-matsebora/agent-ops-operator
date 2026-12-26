// CLASS NAMES FOR A MODULE'S CSS MODULE (console-modules rule c).
//
// A module's stylesheet is a CSS module, so the class names it defines are its own and
// hashed. `classes` turns the module's style map into the one function its pages call:
// it keeps the look's shared class names as they are (the look draws those), maps the
// ones the module defines to their hashed names, and adds the module's own alias beside
// a shared class that one of its rules refines.

export type ClassValue = string | false | null | undefined

export function classes(
  styles: Readonly<Record<string, string>>,
  aliases: Readonly<Record<string, string>> = {},
): (...values: ClassValue[]) => string {
  return (...values) => {
    const out: string[] = []
    for (const value of values) {
      if (!value) continue
      for (const token of value.split(/\s+/)) {
        if (!token) continue
        out.push(styles[token] ?? token)
        const alias = aliases[token]
        if (alias && styles[alias]) out.push(styles[alias])
      }
    }
    return out.join(' ')
  }
}
