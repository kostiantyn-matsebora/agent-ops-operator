import { useMemo, useState, type ReactElement, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import type { Condition, Health, ObjectMeta } from '../../../../api/types'
import { conditionTone, objectAge } from '../../../../model/config'
import { kindIcon, useEntityIcon, type EntityOriginator } from '../../../../model/entityIcon'
import { resolveIcon } from '../../../../model/icon'
import { healthTone } from '../../../../model/overview'
import { plain } from '../../../../model/text'
import { tokenizeLine, type TokenKind } from './yaml'
import './config.css'

// The pieces the three Configuration pages share. Everything cluster- or
// wire-sourced is rendered as a React text node, with tags stripped (`plain`),
// never as markup.

export const age = objectAge

type Tone = 'success' | 'danger' | 'warning' | 'info' | 'custom' | undefined
const PILL: Record<string, string> = { success: 'ok', danger: 'bad', warning: 'warn' }

/** A status pill; `tone` is the model's status vocabulary. */
export function Pill({ tone, title, children }: Readonly<{ tone?: Tone; title?: string; children: ReactNode }>) {
  return (
    <span className={`wk-pill ${(tone && PILL[tone]) || ''}`.trim()} title={title}>
      {children}
    </span>
  )
}

export function Plain({ children, multiline }: Readonly<{ children?: string | null; multiline?: boolean }>) {
  if (!children) return null
  return <span className={multiline ? 'wk-cfg-multi' : undefined}>{plain(children)}</span>
}

export function Dash() {
  return <span className="wk-cfg-dim">—</span>
}

export function PageState({ kind, title, children }: Readonly<{ kind: 'loading' | 'error' | 'empty'; title: string; children?: ReactNode }>) {
  return (
    <main className="wk-pane wk-page wk-cfg" aria-label="Configuration" aria-busy={kind === 'loading' || undefined}>
      <div className="wk-card wk-cfg-state" role={kind === 'error' ? 'alert' : 'status'} data-state={kind}>
        <b>{title}</b>
        {children && <div className="wk-note">{children}</div>}
      </div>
    </main>
  )
}

/** An empty state inside a card. */
export function Empty({ title, children }: Readonly<{ title: string; children?: ReactNode }>) {
  return (
    <div className="wk-cfg-empty">
      <b>{title}</b>
      {children && <div className="wk-note">{children}</div>}
    </div>
  )
}

export function Crumbs({ items }: Readonly<{ items: { label: string; to?: string; icon?: string; kind?: string }[] }>) {
  return (
    <nav className="wk-cfg-crumb" aria-label="Breadcrumb">
      {items.map((c, i) => {
        const last = i === items.length - 1
        const icon = (c.icon || c.kind) && <><EntityIcon kind={c.kind ?? ''} icon={c.icon} /> </>
        return (
          <span key={`${c.label}-${i}`} className="wk-cfg-crumb-item">
            {c.to && !last ? <Link to={c.to}>{icon}{c.label}</Link> : <span aria-current={last ? 'page' : undefined}>{icon}{c.label}</span>}
            {!last && <i aria-hidden="true">›</i>}
          </span>
        )
      })}
    </nav>
  )
}

/**
 * One entity's icon, resolved through the one model every surface shares —
 * never a second implementation. A caller that already holds the resolved or
 * declared reference (a list row's own `icon`, `useEntityIcon()`'s own
 * return) passes it as `icon`; one that only holds `kind`/`name` leaves it
 * undefined and this resolves it itself. The kind's own default is the
 * floor — an `<img>` that 404s or errors swaps to it rather than showing a
 * broken image or nothing at all (`entity-icons`: "A fetched icon fails to
 * load").
 */
export function EntityIcon({
  kind, name, originator, icon, size = '1em',
}: Readonly<{ kind: string; name?: string; originator?: EntityOriginator; icon?: string; size?: string }>): ReactElement | null {
  const entityIcon = useEntityIcon()
  const [failed, setFailed] = useState(false)
  const ref = icon ?? entityIcon(kind, name, originator)
  const fallback = kindIcon(kind)
  const r = resolveIcon(failed ? undefined : ref, fallback)
  if (!r) return null
  if (r.kind === 'path') {
    return (
      <svg viewBox="0 0 24 24" width={size} height={size} fill="currentColor" aria-hidden focusable="false" className="wk-cfg-icon">
        <path d={r.d} />
      </svg>
    )
  }
  if (r.kind === 'image') {
    return <img src={r.src} alt="" width={size} height={size} className="wk-cfg-icon" onError={() => setFailed(true)} />
  }
  return <span aria-hidden>{r.text}</span>
}

/** An entity's icon beside its name — the icon decorative, the name what a reader scans. */
export function EntityName({
  kind, name, originator, icon, size,
}: Readonly<{ kind: string; name: string; originator?: EntityOriginator; icon?: string; size?: string }>) {
  return (
    <span className="wk-cfg-name">
      <EntityIcon kind={kind} name={name} originator={originator} icon={icon} size={size} />
      <Plain>{name}</Plain>
    </span>
  )
}

/**
 * The kind's own icon — its declared default (`aops:<name>`), never
 * `styleFor(kind).glyph`: section 5 cleared `.glyph` for every CRD kind, so
 * reading it here drew nothing (the live bug this fixes).
 */
export function KindGlyph({ kind, size = 18 }: Readonly<{ kind: string; size?: number }>) {
  return <EntityIcon kind={kind} size={`${size}px`} />
}

export function HealthPill({ health }: Readonly<{ health: Health }>) {
  if (health === 'none') return <span className="wk-cfg-dim">reports none</span>
  const t = healthTone(health)
  return <Pill tone={t === 'custom' ? undefined : t}>{health}</Pill>
}

function conditionTitle(c: Condition): string {
  const parts = [plain(c.reason ?? '')]
  if (c.message) parts.push(plain(c.message))
  if (c.lastTransitionTime) parts.push(`since ${age(c.lastTransitionTime)} ago`)
  return parts.filter(Boolean).join('\n')
}

/** Conditions as pills, the reason and message in the title rather than a wall of text. */
export function ConditionChips({ conditions }: Readonly<{ conditions?: Condition[] | null }>) {
  if (!conditions || conditions.length === 0) return <span className="wk-cfg-dim">reports none</span>
  return (
    <span className="wk-cfg-chips">
      {conditions.map((c) => (
        <Pill key={c.type} tone={conditionTone(c.status)} title={conditionTitle(c)}>
          {c.type}
        </Pill>
      ))}
    </span>
  )
}

/** Key/value chips for labels and annotations, the rest behind a count. */
export function KeyValueChips({ values, max = 12 }: Readonly<{ values?: Record<string, string>; max?: number }>) {
  const entries = Object.entries(values ?? {})
  if (entries.length === 0) return <span className="wk-cfg-dim">none</span>
  const shown = entries.slice(0, max)
  const more = entries.length - shown.length
  return (
    <span className="wk-cfg-chips">
      {shown.map(([k, v]) => (
        <span key={k} className="wk-cfg-kvchip" title={plain(`${k}=${v}`)}>
          {plain(`${k}=${v}`)}
        </span>
      ))}
      {more > 0 && (
        <span className="wk-cfg-kvchip more" title={entries.slice(max).map(([k, v]) => plain(`${k}=${v}`)).join('\n')}>
          +{more} more
        </span>
      )}
    </span>
  )
}

/** Object metadata, shown whole: uid, resourceVersion, labels and annotations included. */
export function MetadataCard({ meta, health, conditions }: Readonly<{ meta: ObjectMeta; health?: Health; conditions?: Condition[] | null }>) {
  return (
    <section className="wk-card" aria-label="Metadata">
      <h3 className="wk-cfg-h">Metadata</h3>
      <dl className="wk-kv wk-cfg-kv">
        <dt>Name</dt>
        <dd><Plain>{meta.name}</Plain></dd>
        <dt>Namespace</dt>
        <dd><Plain>{meta.namespace}</Plain></dd>
        {health && (
          <>
            <dt>Health</dt>
            <dd><HealthPill health={health} /></dd>
          </>
        )}
        <dt>Conditions</dt>
        <dd><ConditionChips conditions={conditions} /></dd>
        <dt>Created</dt>
        <dd>
          {meta.creationTimestamp ? `${new Date(meta.creationTimestamp).toLocaleString()} (${age(meta.creationTimestamp)} ago)` : '—'}
        </dd>
        <dt>Labels</dt>
        <dd><KeyValueChips values={meta.labels} /></dd>
        <dt>Annotations</dt>
        <dd><KeyValueChips values={meta.annotations} max={6} /></dd>
        <dt>UID</dt>
        <dd className="wk-cfg-small"><Plain>{meta.uid}</Plain></dd>
        <dt>Resource version</dt>
        <dd className="wk-cfg-small"><Plain>{meta.resourceVersion}</Plain></dd>
      </dl>
    </section>
  )
}

/** A table that scrolls inside its own container, never the page. */
export function TableWrap({ children }: Readonly<{ children: ReactNode }>) {
  return <div className="wk-cfg-tw">{children}</div>
}

/** A YAML viewer that keeps the document: numbered lines, highlight, wrap and copy. */
export function Yaml({ value, title }: Readonly<{ value: string; title: string }>) {
  const [wrap, setWrap] = useState(false)
  const [copied, setCopied] = useState(false)
  const lines = useMemo(() => value.replace(/\n$/, '').split('\n'), [value])
  const gutter = String(lines.length).length

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      setTimeout(() => setCopied(false), 1500)
    } catch {
      setCopied(false)
    }
  }

  return (
    <div className="wk-card">
      <div className="wk-cfg-yamlbar">
        <label className="wk-cfg-switch">
          <input type="checkbox" checked={wrap} onChange={(e) => setWrap(e.target.checked)} /> Wrap long lines
        </label>
        <button type="button" className="wk-btn" onClick={copy} aria-label={`copy ${title}`} title={copied ? 'Copied' : `Copy ${title}`}>
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre
        className={`wk-yaml wk-cfg-yaml${wrap ? ' wrap' : ''}`}
        data-testid="yaml"
        aria-label={title}
        tabIndex={0}
      >
        {lines.map((line, i) => (
          <div key={i} className="wk-cfg-yl">
            <span aria-hidden="true" className="wk-cfg-yn" style={{ minWidth: `${gutter + 1}ch` }}>
              {i + 1}
            </span>
            <span className="wk-cfg-yt">
              {tokenizeLine(line).map((t, j) => (
                <span key={j} className={`wk-cfg-y-${t.kind satisfies TokenKind}`}>
                  {t.text}
                </span>
              ))}
            </span>
          </div>
        ))}
      </pre>
    </div>
  )
}
