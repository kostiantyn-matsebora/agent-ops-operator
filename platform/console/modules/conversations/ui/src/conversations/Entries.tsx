import { type ReactElement, type ReactNode, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import type { Block, ConversationSummary, Message } from '@agentops/console-sdk/api/types'
import {
  copyText, isOwn, replyBlocks, signalAttributes, signalSeverity,
} from '@agentops/console-sdk/model/message'
import type { RunDetails as RunDetailsFact, WorkingRun } from '../model/run'
import { runEventRows } from '../model/run'
import { TESTID, testid } from '@agentops/console-sdk/model/testids'
import { chainStepLabel, useMemberExchange, type WaitedOn } from '../model/thread'
import type { EntityOriginator } from '@agentops/console-sdk/model/entityIcon'
import { Chevron, Icon, SEVERITY_ICON } from '@agentops/console-sdk/ui/icons'
import { EntityIcon } from '@agentops/console-sdk/ui/parts'
import { clock, elapsed } from '../format'
import { CopyButton } from './CopyButton'
import { Markdown } from './Markdown'
import { RunDetails } from './RunDetails'
import { cx } from '../styles'

// One entry of a thread each: a signal, an agent's reply, a person's message,
// a notice, the working card. Each takes the facts the thread model shaped and
// draws them; none computes one.

/**
 * A message, wrapped with its copy control. The control is positioned over the
 * wrapper's corner, so it takes no space and no message changes size when it
 * shows (console-workspace-look).
 */
function Copyable({
  message, text, last, children,
}: Readonly<{ message: Message; text: string; last?: boolean; children: (body: React.RefObject<HTMLDivElement>) => ReactNode }>) {
  const body = useRef<HTMLDivElement>(null)
  return (
    <article className={cx(`wk-r${last ? ' nb' : ''}`)} data-testid={TESTID.message} data-kind={message.kind} data-id={message.id}>
      {children(body)}
      <CopyButton text={text} target={body} />
    </article>
  )
}

// ---- a signal ----------------------------------------------------------------

export function SignalCard({
  message, conversation, last,
}: Readonly<{ message: Message; conversation?: Pick<ConversationSummary, 'source'>; last?: boolean }>): ReactElement {
  const [open, setOpen] = useState(false)
  const severity = signalSeverity(message)
  const attributes = signalAttributes(message, conversation)
  return (
    <Copyable message={message} text={copyText(message, conversation)} last={last}>
      {(body) => (
        <div className={cx("wk-inc")}>
          {/* SEVERITY IS AN ICON, never a chip — conveyed by the `sev-*` class
              (colour) and this small corner badge. The avatar's own glyph is
              always the signal's SOURCE's resolved icon, never a plain bell,
              so the source reads at a glance even for an unrated signal. */}
          <span className={cx(`wk-av${severity ? ` sev-${severity}` : ''}`)} data-severity={severity ?? 'unrated'}>
            <span data-testid={TESTID.signalSourceIcon}>
              <EntityIcon kind="signalsource" name={conversation?.source} />
            </span>
            {severity && (
              <span className={cx("wk-av-badge")}>
                <Icon name={SEVERITY_ICON[severity]} label={`${severity} signal`} />
              </span>
            )}
          </span>
          <div className={cx("wk-msg sig")}>
            {message.sender && <b className={cx("from")}>{message.sender}</b>}
            <div ref={body}>
              <Markdown>{message.text}</Markdown>
            </div>
            <button type="button" className={cx("wk-fold")} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
              <span className={cx("c")}>
                <Chevron dir="right" />
              </span>
              Attributes
            </button>
            {open && (
              <>
                <dl className={cx("wk-attrs")}>
                  {attributes.map(([k, v]) => (
                    <div key={k} style={{ display: 'contents' }}>
                      <dt>{k}</dt>
                      <dd>{v}</dd>
                    </div>
                  ))}
                </dl>
                {message.payload && <Markdown>{'```\n' + message.payload.trim() + '\n```'}</Markdown>}
              </>
            )}
            <small>
              {clock(message.at)}
              {conversation?.source && (
                <>
                  {' · '}
                  <EntityIcon kind="signalsource" name={conversation.source} size="0.85em" />
                  {' '}
                  {conversation.source}
                </>
              )}
              {' · signal'}
            </small>
          </div>
        </div>
      )}
    </Copyable>
  )
}

// ---- an agent's reply ----------------------------------------------------------

function humanLabel(label: string): string {
  const words = label.replace(/[-_]+/g, ' ').trim()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : ''
}

function DetailsFold({ text }: Readonly<{ text: string }>) {
  const [open, setOpen] = useState(false)
  const lines = text.split('\n').filter((l) => l.trim()).length
  return (
    <>
      <div className={cx("wk-rm")}>
        <span>
          Details ({lines} line{lines === 1 ? '' : 's'})
        </span>
        <button type="button" className={cx("wk-lnk")} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          {open ? 'collapse' : 'show'}
        </button>
      </div>
      {open && (
        <div className={cx("wk-sec")}>
          <Markdown>{text}</Markdown>
        </div>
      )}
    </>
  )
}

function ReplyBody({ blocks }: Readonly<{ blocks: Block[] }>) {
  const details = blocks.filter((b) => b.role === 'details')
  return (
    <>
      {blocks.map((b, i) => {
        if (b.role === 'title') {
          return (
            <div key={i} className={cx("wk-ttl")}>
              {b.text}
            </div>
          )
        }
        if (b.role === 'details') return null
        return (
          <section key={i} className={cx("wk-sec")}>
            {b.label && <b>{humanLabel(b.label)}</b>}
            <Markdown>{b.text}</Markdown>
          </section>
        )
      })}
      {details.length > 0 && (
        <div className={cx("wk-mr")}>
          {details.map((d, i) => (
            <DetailsFold key={i} text={d.text} />
          ))}
        </div>
      )}
    </>
  )
}

// The invoked-row test id is the SDK contract's, not a module-private string,
// so the live specs select it through the same helper the UI renders.
export const INVOKED_TESTID = testid.memberInvocation

/** A member the reply opened: always visible, with the controls that open it. */
function Invoked({ member }: Readonly<{ member: ConversationSummary }>) {
  const [open, setOpen] = useState(false)
  const exchange = useMemberExchange(member.name, open)
  const entry = member.causedBy?.entry ?? member.name
  // A member wears its own originator's icon — the Pipeline or Coordinator it
  // was invoked through — the same inheritance `model/thread.ts`'s `useThread`
  // resolves for the root's own mark. A member invoked through an inline
  // capability names neither: its AgentProfile is the one distinctly-iconned
  // object it still names (entity-icons task 23.4, found live).
  const originator: EntityOriginator = member.coordinator
    ? { kind: 'coordinator', name: member.coordinator }
    : member.pipeline
      ? { kind: 'pipeline', name: member.pipeline }
      : { kind: 'agentprofile', name: member.profile }
  return (
    <>
      <div className={cx("wk-rm")} data-testid={INVOKED_TESTID(member.name)}>
        <span>
          <EntityIcon kind="conversation" name={member.name} originator={originator} size="0.9em" />
          {' '}
          Invoked {chainStepLabel(member)} · {(member.phase ?? 'unknown').toLowerCase()}
          {member.errored ? ' · run failed' : ''}
        </span>
        <button
          type="button"
          className={cx("wk-lnk")}
          data-testid={TESTID.memberInvocationToggle}
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
        >
          {open ? 'hide task and answer' : 'show task and answer'}
        </button>
        <Link className={cx("wk-lnk")} to={`/conversations/${encodeURIComponent(member.name)}`} title={`Open ${member.name}`}>
          open conversation →
        </Link>
      </div>
      {open && (
        <div className={cx("wk-rm-body")}>
          {exchange.isLoading && !exchange.loaded && <p>Loading…</p>}
          {(exchange.error || (!exchange.isLoading && !exchange.loaded)) && (
            <p role="alert"><strong>Could not load this member</strong> {String(exchange.error ?? '')}</p>
          )}
          {exchange.loaded && (
            <>
              <h4>Task sent</h4>
              {exchange.task?.text ? <Markdown>{exchange.task.text}</Markdown> : <small>No recorded input</small>}
              <h4>{entry} responded</h4>
              {exchange.result?.text ? <Markdown>{exchange.result.text}</Markdown> : <small>No result yet</small>}
            </>
          )}
        </div>
      )}
    </>
  )
}

/**
 * The agent's own icon: its profile's resolved icon when the reply names
 * one, else the Pipeline/Coordinator it ran through — the same originator
 * `Invoked` resolves for a member. `<Icon name="bot" />` is the absolute
 * last resort, for a reply with no conversation in scope at all (the
 * channel-wide general feed, which binds no single conversation).
 */
function ReplyAvatar({ conversation }: Readonly<{ conversation?: Pick<ConversationSummary, 'profile' | 'pipeline' | 'coordinator'> }>) {
  if (!conversation) return <Icon name="bot" />
  if (conversation.profile) return <EntityIcon kind="agentprofile" name={conversation.profile} />
  const originator: EntityOriginator = conversation.coordinator
    ? { kind: 'coordinator', name: conversation.coordinator }
    : { kind: 'pipeline', name: conversation.pipeline }
  return <EntityIcon kind="conversation" originator={originator} />
}

export function Reply({
  message, members = [], details, last, conversation,
}: Readonly<{
  message: Message
  members?: ConversationSummary[]
  details?: RunDetailsFact
  last?: boolean
  /** The conversation this reply belongs to, for the agent's own resolved icon. Absent on the general feed, which binds no single conversation. */
  conversation?: Pick<ConversationSummary, 'profile' | 'pipeline' | 'coordinator'>
}>): ReactElement {
  const blocks = replyBlocks(message) ?? [{ role: 'section' as const, text: message.text }]
  return (
    <Copyable message={message} text={copyText(message)} last={last}>
      {(body) => (
        <div className={cx("wk-ent")}>
          <span className={cx("wk-av agent")}>
            <ReplyAvatar conversation={conversation} />
          </span>
          <div style={{ minWidth: 0 }}>
            <div className={cx("hd")}>
              <span className="who">{message.sender || 'agent'}</span>
              <time className={cx("wk-at")} dateTime={message.at}>
                {clock(message.at)}
              </time>
            </div>
            <div ref={body}>
              <ReplyBody blocks={blocks} />
            </div>
            {(members.length > 0 || details) && (
              <div className={cx("wk-mr")}>
                {members.map((m) => (
                  <Invoked key={m.name} member={m} />
                ))}
                {details && <RunDetails details={details} />}
              </div>
            )}
          </div>
        </div>
      )}
    </Copyable>
  )
}

// ---- a person's message ----------------------------------------------------------

export function PersonMessage({ message, last }: Readonly<{ message: Message; last?: boolean }>): ReactElement {
  const own = isOwn(message)
  return (
    <Copyable message={message} text={copyText(message)} last={last}>
      {(body) => (
        <div className={cx(`wk-msg ${own ? 'own' : 'relay'}${message.pending ? ' pending' : ''}`)}>
          {!own && message.sender && <b className={cx("from")}>{message.sender}</b>}
          {/* A person's words are drawn as written: never parsed for blocks. */}
          <div ref={body}>
            <Markdown>{message.text}</Markdown>
          </div>
          <small>
            {message.pending ? 'sending…' : <>{clock(message.at)}{own ? ' · delivered ✓' : ''}</>}
          </small>
        </div>
      )}
    </Copyable>
  )
}

export function Notice({ message }: Readonly<{ message: Message }>): ReactElement {
  return (
    <div className={cx("wk-notice")} data-testid={TESTID.message} data-kind={message.kind}>
      <Markdown>{message.text}</Markdown>
    </div>
  )
}

// ---- the run in flight -------------------------------------------------------------

/**
 * ONE card of a fixed size while a run works: elapsed time, the latest event
 * and a count. The count doubles as a disclosure (console-thread-live-cues,
 * design D5) — collapsed by default, so the resting footprint never changes;
 * opening it only reads `working.events`, already in memory, so it triggers
 * no network call.
 */
export function WorkingCard({ working }: Readonly<{ working: WorkingRun }>): ReactElement {
  const [open, setOpen] = useState(false)
  const rows = working.count > 0 ? runEventRows({ events: working.events }) : []
  return (
    <div className={cx("wk-working")} data-testid={TESTID.typing} role="status" aria-label="the agent is working">
      <div className={cx("l1")}>
        <span>Working</span>
        <span className="wk-num">{elapsed(working.elapsed)}</span>
      </div>
      <div className={cx("l2")}>
        <span className={cx("wk-latest")}>{working.latest ? working.latest.label : 'waiting for the runtime'}</span>
        {working.count > 0 && (
          <>
            <span aria-hidden="true"> · </span>
            <button type="button" className={cx("wk-lnk")} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
              {working.count} event{working.count === 1 ? '' : 's'}
            </button>
          </>
        )}
      </div>
      {open && rows.map((e, i) => (
        <div key={`${e.kind}-${i}`} className={cx("wk-rm sub")} data-event={e.kind}>
          <span>{e.label}</span>
          <span className="wk-num">{clock(e.at)}</span>
        </div>
      ))}
      <div className={cx("wk-shimmer")} />
    </div>
  )
}

/** A root with nothing running of its own, waiting on the members it invoked. */
export function WaitingCard({ members }: Readonly<{ members: WaitedOn[] }>): ReactElement {
  return (
    <div className={cx("wk-working wk-waiting")} data-testid="waiting-on-members" role="status" aria-label="waiting on members">
      <div className={cx("l1")}>
        <span>{`Waiting on ${members.length} member${members.length === 1 ? '' : 's'}`}</span>
      </div>
      <ul className={cx("l2 wk-wlist")}>
        {members.map((m) => (
          <li key={m.name}>
            <span className="wk-spin" aria-hidden="true" />
            <Link className={cx("wk-lnk")} to={`/conversations/${encodeURIComponent(m.name)}`}>{m.entry}</Link>
            <span> · {m.phase.toLowerCase()}</span>
          </li>
        ))}
      </ul>
      <div className={cx("wk-shimmer")} />
    </div>
  )
}
