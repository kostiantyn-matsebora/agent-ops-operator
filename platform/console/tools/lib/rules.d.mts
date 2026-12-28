export type Files = Record<string, string>
export function specifiers(body: string): string[]
export function sdkViolations(files: Files): string[]
export function ruleB(id: string, files: Files): string[]
