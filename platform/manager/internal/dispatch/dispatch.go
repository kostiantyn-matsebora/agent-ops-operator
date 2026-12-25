// Package dispatch resolves a Conversation's pending inputs into the next
// work unit for its worker. Semantics ported from claude-runner v0.6:
// strictly serial per conversation, consecutive reply/recurrence inputs are
// batched into one resume, profile prompts win over built-in lane templates.
package dispatch

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

//go:embed templates/task.md
var taskTemplate string

//go:embed templates/investigate.md
var investigateTemplate string

//go:embed templates/reply.md
var replyTemplate string

//go:embed templates/coordinate.md
var coordinateTemplate string

//go:embed templates/format.md
var formatSpec string

// appendFormatSpec adds the shared output-format specification to a work unit
// WHEN THE PROFILE ASKED FOR IT — the block grammar, the fold, the markdown
// subset and a default section set.
//
// ON THE SYSTEM PROMPT, AND IN ONE PLACE, because there are two prompt lanes
// and only one of them is a string the manager holds. A profile with its own
// `prompt` file sends the runtime a PATH plus variables, so nothing here can
// append to it — and the previous shape, which appended to the built-in lane
// templates only, made "is this agent told how to format" a property of whether
// a profile happened to set `prompt`. It is now a property of the profile
// saying so, on both lanes.
//
// It is also where the spec belongs: how an agent SPEAKS is identity, which is
// what SystemPrompt already carries.
//
// `none` APPENDS NOTHING, and that is a declaration rather than a default — the
// field is required, so a profile reaching here has stated its contract.
//
// THE DECLARATION GATES THE PROMPT AND NOTHING ELSE. Output is parsed into blocks
// either way, so a profile that declines this and teaches its own agent the
// grammar still gets folded output, and one that declines everything gets a
// single block — exactly today's rendering.
func appendFormatSpec(unit *WorkUnit, profile *agentopsv1alpha1.AgentProfile) {
	if profile == nil || profile.Spec.OutputFormat != agentopsv1alpha1.OutputFormatBlocks {
		return
	}
	if unit.SystemPrompt == "" {
		unit.SystemPrompt = formatSpec
		return
	}
	unit.SystemPrompt += "\n\n---\n\n" + formatSpec
}

// deliverySection is the delivery wording injected into every prompt. It is a
// constant on purpose: agents produce output, the operator routes it to the
// bound channels through their adapters. An agent never sends chat messages
// itself, so it never needs transport knowledge or channel credentials.
const deliverySection = "Your final printed answer IS the deliverable — it is captured by the runtime's completion report and delivered to every bound channel by the operator (it also lands in the Conversation status and pod logs). Do not attempt to send chat messages yourself."

// WorkUnit is what a worker receives from GET /work.
//
// AllowedTools and ToolsMode together are the WIRING'S HALF of the allowlist,
// not the final one: the runtime composes them with what the agent's own
// definition declares (see EffectiveAllowedTools). Agent names which definition
// that is — the runtime is the only component holding the repository, so it
// needs the name to find the file.
type WorkUnit struct {
	// RunID is a unique id for this unit, echoed back in the completion
	// report.
	RunID string `json:"runId"`
	// Convo is the Conversation this unit belongs to, by its ID — a runtime
	// that echoes this field back on its completion report (rather than its
	// own CONVO_ID env var) must still resolve, since /work/done looks the
	// report's convo up strictly by ID.
	Convo string `json:"convo"`
	// ThreadID is the bound channel's thread id, present only for a
	// conversation bound to exactly one channel. The runtime never posts to
	// it -- the manager delivers to every bound channel after the report.
	ThreadID *string `json:"threadId,omitempty"`
	// RuntimeContextID is the runtime's OWN handle for this conversation's
	// accumulated context, echoed back from the last run. Continue that context,
	// or report that you could not — where it is stored is the runtime's
	// business and the manager assumes nothing about it.
	//
	// Present on EVERY unit of a conversation once it has one, whatever the
	// unit's input type — a member's result and a signal continue the same
	// context a reply does. Empty means "start fresh, nothing is being
	// continued": the conversation's first unit, or a deployment that cannot
	// carry context, which sends none every time, deliberately.
	RuntimeContextID string `json:"runtimeContextId,omitempty"`
	// ResumeSessionID is the former name of `runtimeContextId`, sent alongside
	// it for ONE release so a runtime image can be upgraded independently of
	// the manager. Runtimes must read `runtimeContextId`.
	//
	// DEPRECATED.
	ResumeSessionID string `json:"resumeSessionId,omitempty"`
	// PromptFile is a path under WORKSPACE to render, when the profile
	// supplies its own prompt file. Resolved from the profile's `prompt`
	// field, which may carry a `<repo>:<path>` qualifier naming which
	// resolved repository the path is relative to (multi-repo-workspace
	// design D7) — this is already the absolute path under /workspace, not
	// the qualifier string itself. The runtime renders PromptVars into it.
	PromptFile string `json:"promptFile,omitempty"`
	// PromptText is the fully rendered prompt, when the manager rendered it
	// from a built-in template. Exactly one of PromptFile/PromptText is set.
	PromptText string `json:"promptText,omitempty"`
	// PromptVars is the set of template variables rendered into `promptFile`.
	PromptVars map[string]string `json:"promptVars,omitempty"`
	// Agent is the agent definition's name, for the runtime to resolve from
	// the checked-out repository.
	Agent string `json:"agent,omitempty"`
	// AgentFile is the resolved agent file's absolute path under /workspace,
	// carried instead of `agent`, never beside it: a work unit carries one
	// or the other. The exclusion is enforced at admission on the profile
	// (AgentProfileSpec's own CEL rule); this field is simply sent when the
	// conversation's snapshot carries one.
	AgentFile string `json:"agentFile,omitempty"`
	// SystemPrompt is inline role text the runtime APPENDS to the agent's
	// system prompt. Identity only — it never affects the allowlist.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// AllowedTools is the wiring's half of the tool allowlist,
	// comma-separated.
	AllowedTools string `json:"allowedTools,omitempty"`
	// ToolsMode is "merge" or "overwrite", directing how `allowedTools`
	// composes with the agent definition's own declared tools.
	ToolsMode string `json:"toolsMode,omitempty"`
	// MaxTurns is the profile's turn budget for this run, when set. Lowered to
	// TurnLimit when that is lower.
	MaxTurns int32 `json:"maxTurns,omitempty"`
	// TurnLimit is a HARD ceiling on the model turns of this run, set only
	// when the manager imposes one (a coordinator's `limits.maxMemberTurns`).
	// A runtime that does not enforce `maxTurns` MUST still stop the run here,
	// and report it as failed. Absent means the manager imposes none.
	TurnLimit int32 `json:"turnLimit,omitempty"`
	// RepoContext is "omit" when the conversation's wiring asks the runtime to
	// load none of the repository context (member-repo-context). Sent only for
	// "omit" — absent reads as "load", the way an absent toolsMode reads merge.
	RepoContext string `json:"repoContext,omitempty"`
}

// LowerLimit is the smaller of two ceilings where zero means unset.
func LowerLimit(a, b int32) int32 {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	}
	return min(a, b)
}

// PayloadResolver returns the payload for an input (inline or via ConversationInput).
type PayloadResolver func(item state.InputItem) (string, error)

// EffectiveAllowedTools resolves THE WIRING'S CONTRIBUTION to a conversation's
// allowlist from the toolsets its wiring bound, whose tool lists arrive in ref
// order — concatenated with dedup, first occurrence keeping its position.
//
// This is NOT the final allowlist. The other contributor is the agent's own
// definition (`tools:` in .claude/agents/<agent>.md), which only the runtime
// can read, and the work unit's ToolsMode says how the two compose: merge
// unions them, overwrite passes this result alone. The manager computes one
// half and states which composition applies; the runtime decides the rest.
//
// The profile contributes nothing: capabilities live only on the Pipeline, so
// a conversation whose wiring binds no toolsets contributes an empty string
// here. That is the intended result, not a degradation — under overwrite it
// means the route grants nothing, the same way an unclaimed signal source has
// no route.
//
// Resolution happens per work unit, so editing a toolset takes effect on the
// next dispatch without restarting the runtime pod.
func EffectiveAllowedTools(byRef [][]string) string {
	var out []string
	seen := map[string]bool{}
	for _, tools := range byRef {
		for _, t := range tools {
			t = strings.TrimSpace(t)
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	return strings.Join(out, ",")
}

// singleThread returns the thread id handed to the runtime as context: only
// single-channel conversations expose one, since a mirrored conversation has
// no single thread. The runtime never posts to it — the operator delivers.
func singleThread(c *state.ConversationRecord) *string {
	if len(c.ChannelRefs) == 1 {
		return c.ThreadFor(c.ChannelRefs[0])
	}
	return nil
}

func render(tpl string, vars map[string]string) string {
	// ONE pass over the template. A value is never rescanned, so a payload that
	// contains another placeholder (a member's result quoting `{{FROM}}`, an alert
	// naming `{{DELIVERY_INSTRUCTIONS}}`) stays literal text whatever the map order.
	pairs := make([]string, 0, 2*len(vars))
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tpl)
}

// isRoot reports whether a conversation is a Coordinator's own — the one
// framed as coordination rather than as a repository agent's task. A member
// (`causedBy` alone) is a domain agent and keeps the lane templates: it may
// have a repository, and its framing says so.
func isRoot(c *state.ConversationRecord) bool {
	return c.CoordinatorRef != ""
}

// framed is one work unit's prompt before the lane is chosen: the built-in
// template a member or plain conversation renders, the variables both lanes
// share, and the inputs the unit consumes — whose origins a root is told about.
type framed struct {
	// promptFile is the profile's own prompt file, "" for the built-in lane.
	promptFile string
	// template is the built-in lane template for a non-root conversation.
	template string
	vars     map[string]string
	inputs   []state.InputItem
	// inputBlock is the input as coordinate.md shows it, verbatim: a quoted
	// block for text, a json fence for a signal payload.
	inputBlock string
}

// into fills the unit's prompt lane. The profile's prompt file wins on either
// kind of conversation — an adopter's file is their framing — and gets the same
// variables. Otherwise a Coordinator root renders coordinate.md for EVERY input
// type, in place of the three lane templates, so that a corrective input from
// the manager reads exactly like a member's result or a person's reply. The
// profile's systemPrompt still carries the role; nothing here does.
func (f framed) into(unit *WorkUnit, root bool) {
	if root {
		f.vars["FROM"] = fromLine(f.inputs)
	}
	if f.promptFile != "" {
		unit.PromptFile = f.promptFile
		unit.PromptVars = f.vars
		return
	}
	tpl := f.template
	if root {
		tpl = coordinateTemplate
		f.vars["INPUT"] = f.inputBlock
	}
	unit.PromptText = render(tpl, f.vars)
}

// fromLine is coordinate.md's FROM: one origin phrase per consumed input, in
// input order, joined for a batched resume.
func fromLine(inputs []state.InputItem) string {
	phrases := make([]string, 0, len(inputs))
	for _, in := range inputs {
		phrases = append(phrases, originPhrase(in.Origin))
	}
	return strings.Join(phrases, "; then ")
}

// originPhrase says who one input came from, in the words the root template
// puts in front of the model. Attribution only: the model is told the door the
// input came through, never handed anything to act on by it.
func originPhrase(o *state.InputOrigin) string {
	if o == nil {
		return "an input with no recorded origin"
	}
	switch o.Kind {
	case state.OriginSignal:
		return fmt.Sprintf("a signal on source %s", o.Name)
	case state.OriginChannel:
		if o.Sender != "" {
			return fmt.Sprintf("a person on channel %s (%s)", o.Name, o.Sender)
		}
		return fmt.Sprintf("a person on channel %s", o.Name)
	case state.OriginMember:
		return fmt.Sprintf("the member invoked as %s (conversation %s)", o.Entry, o.Name)
	case state.OriginManager:
		return fmt.Sprintf("the manager, under its rule %s", o.Name)
	}
	return fmt.Sprintf("an input of unrecognized origin kind %q", o.Kind)
}

// quoteBlock renders text verbatim as a markdown blockquote, every line
// prefixed, so a multi-line input stays one block and a fence inside it
// (a recurrence's payload) nests rather than closing the quote.
func quoteBlock(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// jsonFence renders a signal payload as the json block the lane templates use.
func jsonFence(payload string) string {
	return "```json\n" + payload + "\n```"
}

// PendingInputs returns spec inputs that are neither processed nor inflight.
func PendingInputs(c *state.ConversationRecord) []state.InputItem {
	done := map[string]bool{}
	for _, id := range c.ProcessedInputIDs {
		done[id] = true
	}
	if c.Inflight != nil {
		for _, id := range c.Inflight.InputIDs {
			done[id] = true
		}
	}
	var out []state.InputItem
	for _, in := range c.Inputs {
		if !done[in.ID] {
			out = append(out, in)
		}
	}
	return out
}

// NeedsWorker reports whether a conversation has work that requires a runtime
// pod: something queued (on its record, or on its input queue), or something
// already running.
//
// THE ONE DEFINITION OF BUSY. Two callers depend on it meaning the same thing
// in both directions: the reconciler creates a pod when it is true and evicts an
// idle one when it is false, and `/exit` releases a pod only when it is false.
// Restating it on either side would let a conversation an operator was told is
// releasable be one the manager refuses to release — a disagreement that
// surfaces as a bug report about the cap, far from either definition.
//
// queued is the count of inputs waiting on the conversation's input queue, which
// is not part of the record: the caller reads it (inputqueue.Queue.Pending) and
// passes it in, so this stays a pure function of what it is given.
func NeedsWorker(c *state.ConversationRecord, queued int) bool {
	return queued > 0 || len(PendingInputs(c)) > 0 || c.Inflight != nil
}

// Queued counts the inputs waiting on the conversation's input queue, for
// NeedsWorker. A queue that cannot be read counts as one waiting: every caller
// uses the answer to decide NOT to release, evict or close a pod, and a pod kept
// a little longer costs nothing a pod released under an input does not.
func Queued(ctx context.Context, q *inputqueue.Queue, name string) int {
	n, err := q.Pending(ctx, name)
	if err != nil {
		return 1
	}
	return n
}

// Tooling is the wiring's half of a work unit's tool access: the resolved
// contribution of the bound toolsets and the mode composing it with the agent
// definition's own declaration. The caller holds the client that reads the
// bound toolsets; see EffectiveAllowedTools.
type Tooling struct {
	AllowedTools string
	Mode         string
}

// ToolsModeOf returns the binding's mode, defaulting to merge. The CRD defaults
// it too, but a Conversation built in memory (tests, older stored objects) can
// still arrive without one, and an unset mode must never read as overwrite —
// that would silently strip what the agent declared.
func ToolsModeOf(b *agentopsv1alpha1.ToolsetBinding) string {
	if b == nil || b.Mode == "" {
		return agentopsv1alpha1.ToolsModeMerge
	}
	return b.Mode
}

// ToolsModeOfRecord is ToolsModeOf for the binding a conversation record
// carries.
func ToolsModeOfRecord(b *state.ToolsetBinding) string {
	if b == nil || b.Mode == "" {
		return agentopsv1alpha1.ToolsModeMerge
	}
	return b.Mode
}

// Next resolves the next work unit. Returns the unit and the consumed input
// ids, or ok=false when there is nothing to dispatch (inflight or empty).
// contextID is the handle to continue, or "" to start fresh. The CALLER decides
// it, because whether continuity is possible depends on the execution backend —
// which runtime, and whether this deployment gives it somewhere to keep context
// — and resolving that here would put runtime knowledge in the prompt builder.
//
// EVERY unit of a conversation carries the handle once one exists, whatever the
// input's type. A conversation's runtime sees its own context on every turn —
// a member's result, a signal or a task as much as a reply. A unit that
// omitted it ran in a fresh context, and its report (latest-wins) then
// replaced the conversation's real handle with that empty one.
func Next(c *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile, tools Tooling,
	resolve PayloadResolver, now time.Time, contextID string) (WorkUnit, []string, bool, error) {
	unit, ids, ok, err := next(c, profile, tools, resolve, now, contextID)
	if ok && err == nil && contextID != "" {
		unit.RuntimeContextID = contextID
		unit.ResumeSessionID = contextID
	}
	return unit, ids, ok, err
}

// Fixed text and layouts of a work unit's prompt and run id.
const (
	recurrenceNoticeHead = "[automatic notification — this signal fired AGAIN; this is not a user reply]\n```json\n"
	recurrenceNoticeTail = "\n```\nRe-assess with your previous context: has anything changed? Update the diagnosis or proposed fix if needed; keep it short if nothing changed."
	inputBatchSeparator  = "\n---\n"
	runIDLayout          = "2006-01-02T15-04-05-000Z"
	resumeRunIDSuffix    = "-resume"
)

// unitBuild is what every input type's lane shares while one work unit is
// assembled: the conversation, the unit under construction and the names the
// lane templates put in front of the model.
type unitBuild struct {
	c               *state.ConversationRecord
	unit            WorkUnit
	agentName       string
	runID           string
	taskPromptFile  string
	replyPromptFile string
}

func next(c *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile, tools Tooling,
	resolve PayloadResolver, now time.Time, contextID string) (WorkUnit, []string, bool, error) {

	if c.Inflight != nil {
		return WorkUnit{}, nil, false, nil
	}
	pending := PendingInputs(c)
	if len(pending) == 0 {
		return WorkUnit{}, nil, false, nil
	}
	b := newUnitBuild(c, profile, tools, pending[0], now)
	unit, ids, err := b.laneUnit(pending, resolve, contextID)
	if err != nil {
		return WorkUnit{}, nil, false, err
	}
	return unit, ids, true, nil
}

// UnitInputs is what NextInput resolves a unit against beside the conversation
// and the input: the wiring and the clock, and the context handle to continue.
type UnitInputs struct {
	Profile   *agentopsv1alpha1.AgentProfile
	Tools     Tooling
	Resolve   PayloadResolver
	Now       time.Time
	ContextID string
}

// NextInput resolves the work unit of ONE input a claim of the conversation's
// input queue handed out. The queue gives one input per run, so there is no
// batching: the unit is the lane the input's type names, framed exactly as
// Next frames it. Like Next, every unit carries the context handle once one
// exists.
func NextInput(c *state.ConversationRecord, item state.InputItem, in UnitInputs) (WorkUnit, error) {
	b := newUnitBuild(c, in.Profile, in.Tools, item, in.Now)
	contextID := in.ContextID
	unit, _, err := b.laneUnit([]state.InputItem{item}, in.Resolve, contextID)
	if err != nil {
		return WorkUnit{}, err
	}
	if contextID != "" {
		unit.RuntimeContextID = contextID
		unit.ResumeSessionID = contextID
	}
	return unit, nil
}

// laneUnit frames pending[0], and any consecutive inputs its lane batches with
// it, as the unit its type names. It returns the ids the unit consumed.
func (b *unitBuild) laneUnit(pending []state.InputItem, resolve PayloadResolver, contextID string) (WorkUnit, []string, error) {
	first := pending[0]
	switch first.Type {
	case state.InputTask, state.InputJob:
		return b.freshTask(first, resolve, b.taskPromptFile)
	case state.InputAlert:
		return b.alertUnit(first, resolve)
	case state.InputReply, state.InputRecurrence:
		return b.replyUnit(pending, resolve, contextID)
	default:
		return WorkUnit{}, nil, fmt.Errorf("unknown input type %q", first.Type)
	}
}

// newUnitBuild resolves everything a unit carries regardless of its input
// type: the profile's fields, the agent identity and the prompt files.
func newUnitBuild(c *state.ConversationRecord, profile *agentopsv1alpha1.AgentProfile, tools Tooling,
	first state.InputItem, now time.Time) *unitBuild {
	unit := WorkUnit{
		Convo:        c.ID,
		ThreadID:     singleThread(c),
		AllowedTools: tools.AllowedTools,
		ToolsMode:    tools.Mode,
		MaxTurns:     LowerLimit(profile.Spec.MaxTurns, c.TurnLimit),
		TurnLimit:    c.TurnLimit,
		SystemPrompt: profile.Spec.SystemPrompt,
	}
	// Sent only for "omit" (member-repo-context design D6) — "load" and
	// absent both reach the runtime as an absent field, the way an unset
	// ToolsMode reads merge.
	if c.RepoContext == agentopsv1alpha1.RepoContextOmit {
		unit.RepoContext = c.RepoContext
	}
	// ONE call, before any lane branches: both prompt lanes get the same
	// treatment, and a new lane cannot forget it.
	appendFormatSpec(&unit, profile)

	agentName := profile.Spec.Agent
	// DEPRECATED DUAL-READ, one release only. Nothing writes InputItem.Agent
	// any more — the `/<pipeline>:<agent>` form is gone, because a caller
	// selecting its own agent reaches past the wiring that originated it. This
	// branch exists so an input QUEUED BEFORE the upgrade still dispatches to
	// the agent it was parsed with, rather than silently changing agent
	// mid-conversation on a manager restart. Delete it with the field.
	if first.Agent != "" {
		agentName = first.Agent
	}
	// The runtime resolves .claude/agents/<agent>.md from this — the same name
	// the lane templates put in front of the model, so the definition it reads
	// and the definition its tools come from are always the same file.
	unit.Agent = agentName
	// AgentFile (multi-repo-workspace) rides beside Agent rather than
	// replacing it here — the two are exclusive by the profile's own CEL
	// rule, enforced at admission, so sending both costs nothing and a
	// runtime simply picks whichever is set.
	if c.AgentFile != nil {
		unit.AgentFile = workspacePath(c.Repositories, c.AgentFile.Repo, c.AgentFile.Path)
	}
	return &unitBuild{
		c:         c,
		unit:      unit,
		agentName: agentName,
		runID:     now.UTC().Format(runIDLayout),
		// prompt/replyPrompt resolve ONCE, against this conversation's own
		// snapshot, whatever lane ends up using them — a `<repo>:<path>`
		// qualifier (design D7) is parsed here and nowhere else.
		taskPromptFile:  resolvePromptPath(profile.Spec.Prompt, c.Repositories, c.AgentFile),
		replyPromptFile: resolvePromptPath(profile.Spec.ReplyPrompt, c.Repositories, c.AgentFile),
	}
}

// freshTask frames one input's text as a new task run. promptFile is the
// profile's own prompt, "" for the built-in lane.
func (b *unitBuild) freshTask(first state.InputItem, resolve PayloadResolver, promptFile string) (WorkUnit, []string, error) {
	payload, err := resolve(first)
	if err != nil {
		return WorkUnit{}, nil, err
	}
	b.unit.RunID = b.runID
	framed{
		promptFile: promptFile,
		template:   taskTemplate,
		vars:       map[string]string{"AGENT_NAME": b.agentName, "USER_TASK": payload, "DELIVERY_INSTRUCTIONS": deliverySection},
		inputs:     []state.InputItem{first},
		inputBlock: quoteBlock(payload),
	}.into(&b.unit, isRoot(b.c))
	return b.unit, []string{first.ID}, nil
}

// alertUnit frames a signal input as an investigation run.
func (b *unitBuild) alertUnit(first state.InputItem, resolve PayloadResolver) (WorkUnit, []string, error) {
	payload, err := resolve(first)
	if err != nil {
		return WorkUnit{}, nil, err
	}
	b.unit.RunID = b.runID
	framed{
		promptFile: b.taskPromptFile,
		template:   investigateTemplate,
		vars:       map[string]string{"AGENT_NAME": b.agentName, "SIGNAL_JSON": payload, "ALERTS_JSON": payload, "DELIVERY_INSTRUCTIONS": deliverySection},
		inputs:     []state.InputItem{first},
		inputBlock: jsonFence(payload),
	}.into(&b.unit, isRoot(b.c))
	return b.unit, []string{first.ID}, nil
}

// replyUnit frames a reply or recurrence as a resume of the conversation's
// context, batching the consecutive inputs of the same type.
func (b *unitBuild) replyUnit(pending []state.InputItem, resolve PayloadResolver, contextID string) (WorkUnit, []string, error) {
	first := pending[0]
	if contextID == "" {
		// nothing to continue — degrade to a task around the text (v0.6
		// behavior). Reached both before the first run has produced a handle
		// and in a deployment that cannot carry context at all, where the
		// handle is withheld deliberately.
		return b.freshTask(first, resolve, "")
	}
	batch, texts, err := batchSameType(pending, resolve)
	if err != nil {
		return WorkUnit{}, nil, err
	}
	ids := make([]string, 0, len(batch))
	for _, in := range batch {
		ids = append(ids, in.ID)
	}
	joined := strings.Join(texts, inputBatchSeparator)
	if first.Type == state.InputRecurrence {
		joined = recurrenceNoticeHead + joined + recurrenceNoticeTail
	}
	b.unit.RunID = b.runID + resumeRunIDSuffix
	// Both names for one release: the current one, and the retired spelling
	// so a runtime image upgrades independently of the manager.
	b.unit.RuntimeContextID = contextID
	b.unit.ResumeSessionID = contextID
	framed{
		promptFile: b.replyPromptFile,
		template:   replyTemplate,
		vars:       map[string]string{"USER_REPLY": joined, "AGENT_NAME": b.agentName, "DELIVERY_INSTRUCTIONS": deliverySection},
		inputs:     batch,
		inputBlock: quoteBlock(joined),
	}.into(&b.unit, isRoot(b.c))
	return b.unit, ids, nil
}

// batchSameType collects the consecutive pending inputs sharing the first one's
// type into one resume, with their resolved payloads in the same order. The
// first input's payload failing is the unit's error; a later one failing ends
// the batch there, leaving that input pending for the next dispatch.
func batchSameType(pending []state.InputItem, resolve PayloadResolver) ([]state.InputItem, []string, error) {
	first := pending[0]
	p, err := resolve(first)
	if err != nil {
		return nil, nil, err
	}
	batch, texts := []state.InputItem{first}, []string{p}
	for _, in := range pending[1:] {
		if in.Type != first.Type {
			break
		}
		p, err := resolve(in)
		if err != nil {
			break
		}
		batch = append(batch, in)
		texts = append(texts, p)
	}
	return batch, texts, nil
}
