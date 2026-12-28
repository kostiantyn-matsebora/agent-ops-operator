import { useId } from 'react'
import { usePaletteContext, usePaletteStore } from '@agentops/console-sdk'
import { TESTID } from '@agentops/console-sdk/model/testids'

// The theme control, rendered by every look's header beside the look switcher.
//
// ABSENT while one theme is registered (console-theming): a control with one
// choice is clutter. A native select, for the reason LookSwitcher is one.
// Choosing stores the theme and applies it at once, through the root.

export function ThemeSelect({ className }: Readonly<{ className?: string }>) {
  const { active, themes } = usePaletteContext()
  const choose = usePaletteStore((s) => s.choose)
  const id = useId()
  if (themes.length < 2) return null

  return (
    <span
      className={className}
      data-testid={TESTID.themeSelect}
      data-active={active}
      style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
    >
      <label htmlFor={id}>Theme</label>
      <select
        id={id}
        value={active}
        onChange={(e) => choose(e.target.value)}
        style={{ font: 'inherit', padding: '4px 6px', borderRadius: 4 }}
      >
        {themes.map((t) => (
          <option key={t.id} value={t.id}>
            {t.label}
          </option>
        ))}
      </select>
    </span>
  )
}
