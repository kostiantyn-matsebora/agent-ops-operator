{{- /*
The substrate facts, resolved ONCE and readable from every subchart.

Every helper here reads `.Values.global` and nothing else, deliberately: a
subchart is rendered with its own context, so a helper reaching for a top-level
parent value would resolve to the subchart's values instead of failing —
silently disagreeing with the parent about the agent's identity or its power.
`global.` is the only scope both contexts share, which is why the canonical keys
live there.

NAMED TEMPLATES ARE GLOBAL IN HELM, AND THAT IS THE PART NOBODY REMEMBERS. The
`kubernetes` bundle CALLS `agentops.runtimeWriteRules` to build its MCP server's
RBAC, and inside that call only the SUBCHART's `.Values.global` resolves. So the
values these helpers read have to live under `global.` even when the parent is
the only thing that writes them.
*/ -}}

{{- /* THE FLOOR — the ServiceAccount a runtime pod runs as when neither its
Pipeline nor its AgentRuntime names one, and the account this chart ALWAYS
renders and NEVER binds anything to.

It is a CONSTANT rather than a value, because it is the one account whose
meaning is "holds nothing". A configurable floor is a floor somebody can point
at an account that holds something. */ -}}
{{- define "agentops.floorServiceAccount" -}}
agentops-runtime
{{- end -}}

{{- /* THE CONVERSATIONS NAMESPACE (split-conversation-namespace), resolved
ONCE — every other template calls this rather than inlining the
`global.agentops.conversationNamespace` / `.Release.Namespace` comparison,
so there is exactly one place that decides where a runtime pod, everything
it mounts or resolves, and the two CronJobs that mount the same claims live.

Reads `global.` for the same forcing `agentops.runtimeServiceAccount` does:
`chart/charts/kubernetes` calls this too, and a subchart sees no other
parent scope. Empty (an operator clearing the value, or a subchart context
with none set) falls back to the RELEASE namespace, which is what
single-namespace mode is — the shipped default is the non-empty
`agent-ops-conversations`, so a fresh install splits unless told not to. */ -}}
{{- define "agentops.conversationNamespace" -}}
{{- dig "agentops" "conversationNamespace" "" (.Values.global | default dict) | default .Release.Namespace -}}
{{- end -}}

{{- /* THE NAMESPACES A SECRET MUST EXIST IN WHEN BOTH A RUNTIME POD AND A
CONTROL-NAMESPACE WORKLOAD READ IT, space separated. A Secret only a runtime
pod reads renders in `agentops.conversationNamespace` alone, never here. The kubelet reads a Secret only from its own pod's namespace, and
the manager copies none, so a credential a runtime pod's env or MCP header
names has to be rendered into the conversations namespace as well as the
release's own (an MCP server Deployment still reads it there). One namespace
when the two are the same. Range over it with `splitList " "`. */ -}}
{{- define "agentops.runtimeSecretNamespaces" -}}
{{- .Release.Namespace -}}
{{- if include "agentops.namespacesSplit" . }} {{ include "agentops.conversationNamespace" . }}{{ end -}}
{{- end -}}

{{- /* TRUE ("true" or "") WHEN THE TWO NAMESPACES DIFFER — the one place
that decides whether a template renders ONE merged object (today's layout,
byte-identical) or TWO split ones. Every such conditional in this chart
calls this rather than comparing the two namespaces inline, which is what
keeps "equal values reproduce today's render" a property of ONE helper
instead of a rule every template has to remember to apply. */ -}}
{{- define "agentops.namespacesSplit" -}}
{{- if ne (include "agentops.conversationNamespace" .) .Release.Namespace -}}
true
{{- end -}}
{{- end -}}

{{- /* WHETHER THE CHART CREATES THE CONVERSATIONS NAMESPACE. Returns "true"
or "". Defaults true; an operator who already created it, or who points
this release at a namespace another release owns, sets
`global.agentops.createConversationNamespace: false`. */ -}}
{{- define "agentops.createConversationNamespaceEnabled" -}}
{{- if dig "agentops" "createConversationNamespace" true (.Values.global | default dict) -}}
true
{{- end -}}
{{- end -}}

{{- /* THE DEFAULT IDENTITY a runtime declares, and therefore what a Pipeline
naming no `serviceAccountName` inherits.

IT IS A REFERENCE THIS CHART DOES NOT CREATE — naming is not creating, the
posture adapters already have. Its default is the floor above, so an install
that says nothing grants nothing; point it at an account of your own and the
floor is still rendered, which is what keeps `agentops-runtime` available for
naming on one Pipeline to take that route back to nothing. */ -}}
{{- define "agentops.runtimeServiceAccount" -}}
{{- dig "agentops" "runtimeDefaults" "serviceAccountName" "" (.Values.global | default dict) | default (include "agentops.floorServiceAccount" .) -}}
{{- end -}}

{{- /* MAY AN ACTING AGENT CAUSE A POD TO EXIST, OR ENTER ONE?

DEFAULT FALSE, and this is the flag that decides whether "no runtime identity
may read Secrets" is TRUE or merely WRITTEN DOWN.

THE RBAC RULES REFUSING `secrets` DO NOT SURVIVE POD EXECUTION. The KUBELET
resolves a Secret when it builds a pod, so an agent that can create a pod
mounting one — or exec into a pod that already has one — reads the value having
never asked the API server for a Secret. `secrets: get` is never evaluated.
Demonstrated on a live cluster against this very role: pod created, pod log
read, secret value returned, every one of the seven `secrets` verbs denied
throughout.

SO THE GATE IS "MAY A POD BE PRODUCED OR ENTERED", NOT "MAY A POD BE CREATED".
Gating `pods: create` alone closes nothing: `create` on a Job, Deployment,
StatefulSet or DaemonSet produces a pod spec that can reference a Secret, and
`update`/`patch` on an existing one edits the pod template to add the mount.
Every one of those is the same path with more steps.

WHAT AN AGENT KEEPS WITH THIS OFF, which is still a real operator: it reads
everything it is scoped to, scales workloads, deletes and evicts pods, cordons
nodes, deletes workloads, and creates or edits ConfigMaps, Services, Ingresses,
NetworkPolicies, PDBs, HPAs and PVCs. What it loses is the ability to RUN NEW
CODE — which is the same thing as the ability to read a Secret.

READ FROM `global.agentops.runtimeDefaults`, AND THE READ DOES NOT MOVE. The
`kubernetes` bundle's MCP server role is built by a helper below that calls
this one from SUBCHART context, where only `.Values.global` resolves. Both walls
sit on one path — an agent reaches the cluster THROUGH that server — so they
move together or the hole opens one indirection along. */ -}}
{{- define "agentops.runtimePodExecutionAllowed" -}}
{{- dig "agentops" "runtimeDefaults" "allowPodExecution" false (.Values.global | default dict) | toString -}}
{{- end -}}

{{- /* DOES ANY DECLARED ACCOUNT GRANT ANYTHING AT ALL? Returns "true" or "".

Used only by NOTES.txt. It reads the DECLARED accounts, because that is the only
source of runtime permissions — the floor is bound to nothing in every
configuration, and there is no mode at either level.

IT NO LONGER ANSWERS "CAN AN AGENT ACT", AND THAT IS THE HONEST ANSWER RATHER
THAN A LOST FEATURE. It used to test `rbacMode == "full"`, which the chart could
read because the chart WROTE those verbs. An account now carries rules the
OPERATOR wrote, so summarising them would be this template guessing at YAML it
did not author — and a wrong summary in the one report an operator trusts about
their own grants is worse than no summary. NOTES.txt names the accounts and the
roles; `kubectl describe clusterrole` reads them. */ -}}
{{- define "agentops.anyGrantedAccount" -}}
{{- range $a := (dig "runtime" "serviceAccounts" list (.Values.rbac | default dict)) -}}
{{- if or $a.clusterRoles $a.bindClusterRoles $a.namespaced }}true{{ end -}}
{{- end -}}
{{- end -}}

{{- /* EVERY DECLARED ACCOUNT THAT GRANTS ANYTHING, as "name what-it-declares"
lines. The second field lists the KEYS the entry states, never a summary of the
verbs beneath them. */ -}}
{{- define "agentops.grantingAccounts" -}}
{{- range $a := (dig "runtime" "serviceAccounts" list (.Values.rbac | default dict)) -}}
{{- if or $a.clusterRoles $a.bindClusterRoles $a.namespaced }}
{{- $what := list -}}
{{- if $a.clusterRoles }}{{ $what = append $what (printf "%d ClusterRole(s) it renders" (len $a.clusterRoles)) }}{{ end -}}
{{- if $a.bindClusterRoles }}{{ $what = append $what (printf "%d existing ClusterRole(s)" (len $a.bindClusterRoles)) }}{{ end -}}
{{- if $a.namespaced }}{{ $what = append $what (printf "%d namespaced Role(s)" (len $a.namespaced)) }}{{ end -}}
{{ $a.name }}|{{ join ", " $what }}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* ONE RUNTIME, RESOLVED — a declared entry laid over the release-wide
defaults, so an entry states only what DIFFERS.

Call with `(dict "root" $ "entry" <the entry>)`; returns YAML for `fromYaml`.

IT MERGES TWO LEVELS BY HAND RATHER THAN CALLING `mergeOverwrite`, and that is
not style. mergo skips ZERO values in the source, so a runtime declaring
`egressMediation: {enabled: false}` would silently keep the default `true` —
the one override the egress requirement exists to guarantee. `hasKey` semantics
are the only ones that let a runtime say `false`. */ -}}
{{- define "agentops.mergedRuntime" -}}
{{- $defaults := dig "agentops" "runtimeDefaults" dict (.root.Values.global | default dict) -}}
{{- $entry := .entry | default dict -}}
{{- $out := dict -}}
{{- range $k, $v := $defaults -}}
{{- $_ := set $out $k $v -}}
{{- end -}}
{{- range $k, $v := $entry -}}
{{- $dv := index $defaults $k -}}
{{- if and (kindIs "map" $v) (kindIs "map" $dv) -}}
{{- $sub := dict -}}
{{- range $sk, $sv := $dv -}}{{- $_ := set $sub $sk $sv -}}{{- end -}}
{{- range $sk, $sv := $v -}}{{- $_ := set $sub $sk $sv -}}{{- end -}}
{{- $_ := set $out $k $sub -}}
{{- else -}}
{{- $_ := set $out $k $v -}}
{{- end -}}
{{- end -}}
{{- toYaml $out -}}
{{- end -}}

{{- /* EVERY RUNTIME THIS RELEASE DECLARES, resolved, as a YAML list.

Two things need the whole release's answer rather than the parent's own list:
the manager's bootstrap env (context-sync and egress images are set only when
SOME runtime asks for them) and `agentops.defaultRuntimeGuard`.

A BUNDLE MAY SHIP A RUNTIME, so this cannot read `.Values.runtimes` alone. The
parent can see a subchart's values as `.Values.<subchart>`, which is the one
direction Helm allows, and each runtime-shipping bundle gets a line below.
Adding a vendor bundle means adding that line — there is no way to discover it,
and a bundle whose runtime this list missed would render a CR the guard could
not see. */ -}}
{{- /* THE OLLAMA BUNDLE'S VALUES AS A RUNTIME ENTRY. `endpoint`, `model`, `numCtx`
and `keepAlive` become the env the runtime reads; `env` is laid over them.

A PARENT helper, because two callers need the same answer: the bundle's own
template, and `agentops.declaredRuntimes` — from which the `default` copy is
rendered. When the mapping lived in the bundle's template, the copy carried the
bundle's VALUES and no env at all: a runtime named `default` pointed at nothing.
Call with the bundle's values. */ -}}
{{- define "agentops.ollamaRuntimeEntry" -}}
{{- $v := . -}}
{{- $endpoint := $v.endpoint | required "ollama.endpoint is required when the bundle is enabled — the URL of an Ollama server you already run, e.g. http://ollama.ollama.svc:11434; this bundle deploys none" -}}
{{- /* `model` is OPTIONAL: unset, the runtime uses the server's only pulled model
and fails its runs naming the choices when there are several. */ -}}
{{- $env := list
  (dict "name" "OLLAMA_URL" "value" $endpoint)
  (dict "name" "OLLAMA_MODEL" "value" ($v.model | default "" | toString))
  (dict "name" "OLLAMA_NUM_CTX" "value" ($v.numCtx | default (include "agentops.limit" (dict "v" $v "key" "contextWindow")) | default 8192 | toString))
  (dict "name" "OLLAMA_KEEP_ALIVE" "value" ($v.keepAlive | default "10m" | toString)) -}}
{{- $maxOut := include "agentops.limit" (dict "v" $v "key" "maxOutputTokens") -}}
{{- if $maxOut }}{{ $env = append $env (dict "name" "OLLAMA_NUM_PREDICT" "value" $maxOut) }}{{ end -}}
{{- range ($v.env | default list) }}{{ $env = append $env . }}{{ end -}}
{{- $entry := omit $v "enabled" "global" "endpoint" "model" "numCtx" "keepAlive" "env" "contextWindow" "maxOutputTokens" -}}
{{- $_ := set $entry "env" $env -}}
{{- /* Its own identity (entity-icons D-8): clearing `ollama.icon` must still
render this bundle's own default, never the AgentRuntime kind default. */ -}}
{{- $_ := set $entry "fallbackIcon" "aops:ollama-runtime" -}}
{{- toYaml $entry -}}
{{- end -}}

{{- /* THE COPILOT BUNDLE'S ENTRY. `model` and `maxAiCredits` become the env the
runtime reads, and the credential rides in `env` too — as the valueFrom
reference the shared renderer would otherwise write from `credentialsSecret`.
The renderer refuses an entry stating both `env` and `credentialsSecret`, and
this vendor needs env for its model, so the bundle's own template renders the
Secret and this helper writes the reference. Same helper for the bundle's own
CR and for the parent's `default` copy, so both carry identical env. */ -}}
{{- define "agentops.copilotRuntimeEntry" -}}
{{- $v := . -}}
{{- $env := list -}}
{{- if $v.model }}{{ $env = append $env (dict "name" "COPILOT_MODEL" "value" ($v.model | toString)) }}{{ end -}}
{{- if $v.maxAiCredits }}{{ $env = append $env (dict "name" "COPILOT_MAX_AI_CREDITS" "value" ($v.maxAiCredits | toString)) }}{{ end -}}
{{- range ($v.env | default list) }}{{ $env = append $env . }}{{ end -}}
{{- $cred := $v.credentialsSecret | default dict -}}
{{- if $cred.name }}{{ $env = append $env (dict "name" ($cred.envName | default "COPILOT_GITHUB_TOKEN") "valueFrom" (dict "secretKeyRef" (dict "name" $cred.name "key" ($cred.key | default "githubToken")))) }}{{ end -}}
{{- $entry := omit $v "enabled" "global" "model" "maxAiCredits" "env" "credentialsSecret" -}}
{{- $_ := set $entry "env" $env -}}
{{- /* Its own identity (entity-icons D-8): clearing `copilot.icon` must still
render this bundle's own default, never the AgentRuntime kind default. */ -}}
{{- $_ := set $entry "fallbackIcon" "aops:copilot-runtime" -}}
{{- toYaml $entry -}}
{{- end -}}

{{- /* THE PI BUNDLE'S ENTRY. `provider` and `model` become the env the runtime
reads, and the credential rides in `env` too — as the valueFrom reference the
shared renderer would otherwise write from `credentialsSecret`. The renderer
refuses an entry stating both `env` and `credentialsSecret`, and this vendor
needs env for its provider and model, so the bundle's own template renders
the Secret and this helper writes the reference. Same helper for the bundle's
own CR and for the parent's `default` copy, so both carry identical env.

ALIBABA CLOUD OVERRIDE: when `alibabaCloud.enabled` is true, its provider,
model, token limits and credential REPLACE the top-level values for this
runtime. Resolved HERE so both the bundle's own template and the parent's
`agentops.declaredRuntimes` see the same effective values. */ -}}
{{- define "agentops.piRuntimeEntry" -}}
{{- $v := . -}}
{{- $ac := $v.alibabaCloud | default dict -}}
{{- $acActive := false -}}
{{- if hasKey $ac "enabled" -}}{{- $acActive = $ac.enabled -}}{{- end -}}
{{- $st := $v.strata | default dict -}}
{{- $stActive := false -}}
{{- if hasKey $st "enabled" -}}{{- $stActive = $st.enabled -}}{{- end -}}
{{- if and $acActive $stActive -}}{{- fail "pi.alibabaCloud and pi.strata cannot both be enabled — one provider per pi runtime" -}}{{- end -}}
{{- /* Resolve effective provider settings: alibabaCloud wins when active. */ -}}
{{- $provider := $v.provider -}}
{{- $model := $v.model -}}
{{- $contextWindow := $v.contextWindow -}}
{{- $maxOutputTokens := $v.maxOutputTokens -}}
{{- $cred := $v.credentialsSecret | default dict -}}
{{- if $acActive -}}
{{- /* No invented fallback: the provider id must be one the pi-alibaba-models
extension registers (`alibaba-plan` or `alibaba-cloud`), and the bundle's
values.yaml defaults it. An empty value fails the render, exactly like the
top-level keys. */ -}}
{{- $provider = $ac.provider | required "pi.alibabaCloud.provider is required when Alibaba Cloud is enabled — the pi-alibaba-models provider id: alibaba-plan or alibaba-cloud" -}}
{{- $model = $ac.model | required "pi.alibabaCloud.model is required when Alibaba Cloud is enabled — the chosen provider's own model id" -}}
{{- if hasKey $ac "contextWindow" -}}{{- $contextWindow = $ac.contextWindow -}}{{- end -}}
{{- if hasKey $ac "maxOutputTokens" -}}{{- $maxOutputTokens = $ac.maxOutputTokens -}}{{- end -}}
{{- /* The ACTIVE credential is Alibaba's own, never a silent fall back to the
Anthropic one: a missing name leaves the env without PI_API_KEY and the runtime
fails at START naming it, the bundle's existing posture. */ -}}
{{- $cred = $ac.credentialsSecret | default dict -}}
{{- end -}}
{{- if $stActive -}}
{{- /* Strata's provider id is fixed (`strata`, what pi-strata registers). The
model and baseUrl are the server's own and have no fallback: an empty value
fails the render. The credential is Strata's own, never the Anthropic one. */ -}}
{{- $provider = "strata" -}}
{{- $model = $st.model | required "pi.strata.model is required when Strata is enabled — the Strata server's own model id" -}}
{{- $_ := $st.baseUrl | required "pi.strata.baseUrl is required when Strata is enabled — the Strata OpenAI-compatible endpoint" -}}
{{- if hasKey $st "contextWindow" -}}{{- $contextWindow = $st.contextWindow -}}{{- end -}}
{{- if hasKey $st "maxOutputTokens" -}}{{- $maxOutputTokens = $st.maxOutputTokens -}}{{- end -}}
{{- $cred = $st.credentialsSecret | default dict -}}
{{- end -}}
{{- $provider = $provider | required "pi.provider is required when the bundle is enabled — pi talks to many model providers through one SDK and has none to fall back on" -}}
{{- $model = $model | required "pi.model is required when the bundle is enabled — the chosen provider's own model id" -}}
{{- $generated := list
  (dict "name" "PI_PROVIDER" "value" ($provider | toString))
  (dict "name" "PI_MODEL" "value" ($model | toString))
  (dict "name" "PI_CODE_ENABLED" "value" ((ternary $v.piCode true (hasKey $v "piCode")) | toString)) -}}
{{- /* The pi-alibaba-models extension: ON only when alibabaCloud is active.
PI_ALIBABA_ENABLED gates the runtime's loading of the extension; the region and
any explicit endpoint reach it as env, and the credential above projects to
PI_API_KEY, which the runtime seeds into the provider's own auth store. */ -}}
{{- if $acActive -}}
{{- $generated = append $generated (dict "name" "PI_ALIBABA_ENABLED" "value" "true") -}}
{{- $generated = append $generated (dict "name" "PI_ALIBABA_REGION" "value" (($ac.region | default "international") | toString)) -}}
{{- if $ac.planOpenAI }}{{ $generated = append $generated (dict "name" "PI_ALIBABA_PLAN_OPENAI" "value" ($ac.planOpenAI | toString)) }}{{ end -}}
{{- if $ac.planAnthropic }}{{ $generated = append $generated (dict "name" "PI_ALIBABA_PLAN_ANTHROPIC" "value" ($ac.planAnthropic | toString)) }}{{ end -}}
{{- if $ac.cloudDomain }}{{ $generated = append $generated (dict "name" "PI_ALIBABA_CLOUD_DOMAIN" "value" ($ac.cloudDomain | toString)) }}{{ end -}}
{{- if $ac.cloudApiFormat }}{{ $generated = append $generated (dict "name" "PI_ALIBABA_CLOUD_API_FORMAT" "value" ($ac.cloudApiFormat | toString)) }}{{ end -}}
{{- end -}}
{{- /* The pi-strata extension: ON only when strata is active. PI_STRATA_ENABLED
 gates the runtime; baseUrl and the feature knobs reach strata.json through the
 PI_STRATA_* env, and the credential projects to PI_API_KEY. */ -}}
{{- if $stActive -}}
{{- $generated = append $generated (dict "name" "PI_STRATA_ENABLED" "value" "true") -}}
{{- $generated = append $generated (dict "name" "PI_STRATA_BASE_URL" "value" ($st.baseUrl | toString)) -}}
{{- $session := true -}}
{{- if hasKey $st "session" -}}{{- $session = $st.session -}}{{- end -}}
{{- $generated = append $generated (dict "name" "PI_STRATA_SESSION" "value" ($session | toString)) -}}
{{- if $st.priority }}{{ $generated = append $generated (dict "name" "PI_STRATA_PRIORITY" "value" ($st.priority | toString)) }}{{ end -}}
{{- if $st.prefix }}{{ $generated = append $generated (dict "name" "PI_STRATA_PREFIX" "value" ($st.prefix | toString)) }}{{ end -}}
{{- if $st.reasoning }}{{ $generated = append $generated (dict "name" "PI_STRATA_REASONING" "value" ($st.reasoning | toJson)) }}{{ end -}}
{{- end -}}
{{- /* Use resolved limits: build a synthetic values dict for agentops.limit. */ -}}
{{- $limitV := dict "global" $v.global -}}
{{- if $contextWindow -}}{{- $_ := set $limitV "contextWindow" $contextWindow -}}{{- end -}}
{{- $window := include "agentops.limit" (dict "v" $limitV "key" "contextWindow") -}}
{{- if $window }}{{ $generated = append $generated (dict "name" "PI_CONTEXT_WINDOW" "value" $window) }}{{ end -}}
{{- $limitV2 := dict "global" $v.global -}}
{{- if $maxOutputTokens -}}{{- $_ := set $limitV2 "maxOutputTokens" $maxOutputTokens -}}{{- end -}}
{{- $maxOut := include "agentops.limit" (dict "v" $limitV2 "key" "maxOutputTokens") -}}
{{- if $maxOut }}{{ $generated = append $generated (dict "name" "PI_MAX_TOKENS" "value" $maxOut) }}{{ end -}}
{{- if $cred.name }}{{ $generated = append $generated (dict "name" ($cred.envName | default "PI_API_KEY") "valueFrom" (dict "secretKeyRef" (dict "name" $cred.name "key" ($cred.key | default "apiKey")))) }}{{ end -}}
{{- /* `pi.env` is laid OVER the generated entries: a name it states REPLACES the generated one, so the list never carries a name twice (a duplicate breaks server-side apply). */ -}}
{{- $user := $v.env | default list -}}
{{- $userNames := list -}}
{{- range $user }}{{ $userNames = append $userNames .name }}{{ end -}}
{{- $env := list -}}
{{- range $g := $generated }}{{ if not (has $g.name $userNames) }}{{ $env = append $env $g }}{{ end }}{{ end -}}
{{- range $user }}{{ $env = append $env . }}{{ end -}}
{{- $entry := omit $v "enabled" "global" "provider" "model" "env" "credentialsSecret" "piCode" "contextWindow" "maxOutputTokens" "alibabaCloud" "strata" -}}
{{- $_ := set $entry "env" $env -}}
{{- /* Its own identity (entity-icons D-8): clearing `pi.icon` must still
render this bundle's own default, never the AgentRuntime kind default. */ -}}
{{- $_ := set $entry "fallbackIcon" "aops:pi-runtime" -}}
{{- toYaml $entry -}}
{{- end -}}

{{- /* A MODEL LIMIT (`contextWindow`, `maxOutputTokens`), the bundle's own value
winning over `global.agentops.runtimeDefaults`. Returns the number as text, or
EMPTY when neither is set — unset keeps each runtime's own behaviour. Call with
`(dict "v" <the bundle's values> "key" "<name>")`. */ -}}
{{- define "agentops.limit" -}}
{{- $d := dig "agentops" "runtimeDefaults" dict (.v.global | default dict) -}}
{{- $val := index .v .key | default (index $d .key) -}}
{{- if $val }}{{ int64 $val }}{{ end -}}
{{- end -}}

{{- define "agentops.declaredRuntimes" -}}
{{- $root := . -}}
{{- $out := list -}}
{{- range $e := ($root.Values.runtimes | default list) -}}
{{- $out = append $out (fromYaml (include "agentops.mergedRuntime" (dict "root" $root "entry" $e))) -}}
{{- end -}}
{{- /* The runtime-shipping bundles. One line each, and there is no way to
discover them: a bundle whose runtime this list missed would render a CR the
default-runtime guard could not see, and the manager's bootstrap env would miss
the sidecar and proxy images that runtime asked for. `ollama` proved the point:
its first render passed every test but this guard, which reported "(none)". */ -}}
{{- range $key := list "claude" "ollama" "copilot" "claude-cli" "pi" -}}
{{- $bv := index $root.Values $key -}}
{{- if and $bv $bv.enabled -}}
{{- $entry := omit $bv "enabled" "global" -}}
{{- if has $key (list "claude" "claude-cli" "copilot") -}}{{- range $k := list "contextWindow" "maxOutputTokens" -}}{{- if index $bv $k -}}{{- fail (printf "%s.%s is set, but the %s runtime has no setting to carry it — its vendor SDK offers none; set it on pi or ollama, or in global.agentops.runtimeDefaults (which only runtimes that support it read)" $key $k $key) -}}{{- end -}}{{- end -}}{{- end -}}
{{- if eq $key "ollama" -}}{{- $entry = fromYaml (include "agentops.ollamaRuntimeEntry" $bv) -}}{{- end -}}
{{- if eq $key "copilot" -}}{{- $entry = fromYaml (include "agentops.copilotRuntimeEntry" $bv) -}}{{- end -}}
{{- if eq $key "pi" -}}{{- $entry = fromYaml (include "agentops.piRuntimeEntry" $bv) -}}{{- end -}}
{{- $out = append $out (fromYaml (include "agentops.mergedRuntime" (dict "root" $root "entry" $entry))) -}}
{{- end -}}
{{- end -}}
{{- toYaml $out -}}
{{- end -}}

{{- /* WHICH RUNTIME ANSWERS TO `default`.

Every runtime renders under its OWN name — `claude`, `ollama`, whatever a
`runtimes:` entry says — and the parent renders ONE MORE CR named `default`,
a copy of the runtime this helper picks: the one flagged `default: true`, or,
with none flagged, the FIRST configured (top-level `runtimes:` in order, then
the bundles in the order `agentops.declaredRuntimes` lists them). One runtime
alone is therefore always the default. Two flagged is refused by the guard.

EVERY RUNTIME IS OPTIONAL, and this is what makes it so: turning the reference
bundle off and another on needs no rename, and the CR a route resolves to is
still one named `default`, which is what keeps the manager out of it. Returns
the chosen entry as YAML, or nothing when no runtime is declared. */ -}}
{{- define "agentops.defaultRuntimeEntry" -}}
{{- $declared := fromYamlArray (include "agentops.declaredRuntimes" .) -}}
{{- $pick := dict -}}
{{- range $rt := $declared -}}{{- if and $rt.default (not $pick) -}}{{- $pick = $rt -}}{{- end -}}{{- end -}}
{{- if and (not $pick) $declared -}}{{- $pick = first $declared -}}{{- end -}}
{{- if $pick -}}{{- toYaml $pick -}}{{- end -}}
{{- end -}}

{{- /* THE STATE-STORE BACKENDS: the names of the backends that ship a bundle. A
backend's bundle is the values key of the SAME name, rendered from the
PARENT's own template (never natively from the bundle's own
`chart/charts/<name>/templates/`, which cannot see `stateStore.backend` —
chart.md: "A SUBCHART READS NO PARENT SCOPE BUT `global.`"). `kube` is the
baseline and has NO bundle. A later backend bundle adds its name HERE, and
its render tests with it. */ -}}
{{- define "agentops.stateStoreBackends" -}}
{{- toYaml (list "nats") -}}
{{- end -}}

{{- /* THE SELECTED STATE-STORE BACKEND. `nats` is the default as of
nats-state-store-default (D-9); `kube` is the one name that is never in
`agentops.stateStoreBackends` and renders no bundle. */ -}}
{{- define "agentops.stateBackend" -}}
{{- (.Values.stateStore | default dict).backend | default "nats" -}}
{{- end -}}

{{- /* THE STATE-STORE GUARD.

`stateStore.backend` selects ONE backend, and that backend's bundle follows
the selector ON ITS OWN — a bundle's `enabled` carries no literal default, so
"left alone" and "explicitly agrees with the selector" render identically.
Fails the render, naming the value and the contradiction, on:

  (a) a backend that is neither `kube` nor a known bundle
  (b) a known bundle's `enabled` HAND-SET to the opposite of what the
      selector needs for it — true while another backend is selected, or
      false while this one is (nats-state-store-default D-9)

`hasKey` is what tells "hand-set" apart from "left alone": a bundle whose
values.yaml ships no `enabled` default (nats's does not) answers `hasKey`
false until an adopter (or this chart's own values.yaml) writes one, so the
selector alone decides and this guard checks nothing.

IT READS NO CLUSTER, so it protects a GitOps render exactly as it protects an
interactive one. */ -}}
{{- define "agentops.stateStoreGuard" -}}
{{- $backend := include "agentops.stateBackend" . -}}
{{- if eq $backend "nats" -}}
{{- $pods := int (include "agentops.natsReplicas" .) -}}
{{- $copies := int (include "agentops.natsStorageReplicas" .) -}}
{{- if and (lt $pods 3) (not .Values.global.demo.enabled) -}}
{{- fail (printf "nats.replicas=%d is refused: outside demo mode the NATS server needs at least 3 pods. Set nats.replicas to 3 or more." $pods) -}}
{{- end -}}
{{- if gt $copies $pods -}}
{{- fail (printf "nats.storageReplicas=%d exceeds nats.replicas=%d: a stream cannot keep more copies than there are servers." $copies $pods) -}}
{{- end -}}
{{- end -}}
{{- $known := fromYamlArray (include "agentops.stateStoreBackends" .) -}}
{{- if and (ne $backend "kube") (not (has $backend $known)) -}}
{{- fail (printf "stateStore.backend=%q is not a known state backend (known: %s)" $backend (join ", " (concat (list "kube") $known))) -}}
{{- end -}}
{{- range $b := $known -}}
{{- $bv := index $.Values $b | default dict -}}
{{- if hasKey $bv "enabled" -}}
{{- $want := eq $backend $b -}}
{{- if ne $bv.enabled $want -}}
{{- if $want -}}
{{- fail (printf "stateStore.backend=%q conflicts with %s.enabled=%v: the selector picks exactly one backend, and %s.enabled is hand-set to the opposite of what that needs. Remove %s.enabled — it follows the selector on its own." $backend $b $bv.enabled $b $b) -}}
{{- end -}}
{{- fail (printf "stateStore.backend=%q conflicts with %s.enabled=%v: the selector picks exactly one backend, and %s.enabled is hand-set to the opposite of what that needs. Remove %s.enabled — it follows the selector on its own — or set stateStore.backend to %q." $backend $b $bv.enabled $b $b $b) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* THE COMMAND BUS BACKEND (design async-command-bus D-1/D-13).

Independent of `agentops.stateBackend` above — an install may run the
`kube` state store with the `nats` command bus, or the reverse. `nats` is
the default, matching the manager's own `COMMANDBUS_BACKEND` default
(cmd/manager/commandbus.go: unset resolves to `memory` there ONLY because
a direct run outside this chart has no bundle to point at — the chart
always states its choice explicitly, so a rendered install is never
silently "unset"). */ -}}
{{- define "agentops.commandBusBackend" -}}
{{- (.Values.commandBus | default dict).backend | default "nats" -}}
{{- end -}}

{{- /* WHETHER THE COMMAND BUS'S OWN `nats` BUNDLE RENDERS, as opposed to an
external `commandBus.nats.url`.

`false` outright when the backend is not `nats` — `memory` renders no
bundle and needs no URL. Otherwise:

  - `commandBus.nats.enabled` HAND-SET (hasKey) wins outright, in either
    direction — this is what lets `agentops.commandBusGuard` catch an
    explicit contradiction.
  - Left unset, the bundle renders exactly when no `commandBus.nats.url`
    is given — the default D-13 names ("the default renders a bundle"),
    with a URL as the opt-out an adopter states by setting ONE value
    rather than two.
*/ -}}
{{- define "agentops.commandBusNatsBundleEnabled" -}}
{{- $backend := include "agentops.commandBusBackend" . -}}
{{- $nats := (.Values.commandBus | default dict).nats | default dict -}}
{{- $urlSet := ne ($nats.url | default "") "" -}}
{{- if ne $backend "nats" -}}
{{- "false" -}}
{{- else if hasKey $nats "enabled" -}}
{{- if $nats.enabled -}}true{{- else -}}false{{- end -}}
{{- else if eq (include "agentops.commandBusNatsShared" .) "true" -}}
{{- "false" -}}
{{- else -}}
{{- if $urlSet -}}false{{- else -}}true{{- end -}}
{{- end -}}
{{- end -}}

{{- /* THE DEFAULT: THE COMMAND BUS SHARES THE STATE STORE'S NATS. No
second server, no second set of volumes, no value to set. True exactly when
the backend is `nats`, nothing was hand-set (`commandBus.nats.enabled`
absent, `commandBus.nats.url` empty) and the state store's own `nats` bundle
renders. The two keep independent bucket scopes on the one server (design
D-1), and the manager reaches it with the state store's own connection facts.
Setting `commandBus.nats.enabled: true` opts into a dedicated bundle,
`commandBus.nats.url` into an external server. */ -}}
{{- define "agentops.commandBusNatsShared" -}}
{{- $nats := (.Values.commandBus | default dict).nats | default dict -}}
{{- if and (eq (include "agentops.commandBusBackend" .) "nats") (not (hasKey $nats "enabled")) (eq ($nats.url | default "") "") (eq (include "agentops.stateBackend" .) "nats") -}}
{{- "true" -}}
{{- else -}}
{{- "false" -}}
{{- end -}}
{{- end -}}

{{- /* THE SECRET THE MANAGER READS THE COMMAND BUS CREDENTIAL FROM: the state
store's own when shared, the command bus's otherwise. */ -}}
{{- define "agentops.commandBusCredentialSecret" -}}
{{- if eq (include "agentops.commandBusNatsShared" .) "true" -}}
{{- include "nats.credentialSecretName" (dict "nats" .Values.nats) -}}
{{- else -}}
{{- include "commandbus.credentialSecretName" (dict "commandbus" .Values.commandBus.nats) -}}
{{- end -}}
{{- end -}}

{{- /* THE COMMAND BUS CONNECTION URL the manager is wired with
(templates/deployment.yaml's own COMMANDBUS_NATS_URL) — the rendered
bundle's client Service when it renders, else the explicit
`commandBus.nats.url` the guard has already confirmed is the only other
option. */ -}}
{{- define "agentops.commandBusNatsURL" -}}
{{- if eq (include "agentops.commandBusNatsShared" .) "true" -}}
{{- printf "nats://agentops-nats-client.%s.svc:4222" .Release.Namespace -}}
{{- else if eq (include "agentops.commandBusNatsBundleEnabled" .) "true" -}}
{{- printf "nats://agentops-commandbus-client.%s.svc:4222" .Release.Namespace -}}
{{- else -}}
{{- ((.Values.commandBus | default dict).nats | default dict).url | default "" -}}
{{- end -}}
{{- end -}}

{{- /* THE COMMAND BUS GUARD (design D-13). Fails the render, naming the
exact value, on:

  (a) `commandBus.backend` neither `memory` nor `nats`.
  (b) backend `nats` with BOTH a URL and the bundle resolving enabled —
      "exactly one of a rendered bundle or a URL".
  (c) backend `nats` with NEITHER a URL nor the bundle resolving enabled —
      the same "exactly one" requirement, from the other side.
  (d) backend `nats` with a URL set and no credential of its own
      (`commandBus.nats.auth.user`/`.password`/`.existingSecret` all
      empty) — "a URL needs its own credential".
  (e) backend `memory` with `.Values.replicas` above 1 — mirrors the
      manager's OWN runtime refusal of the identical contradiction
      (cmd/manager/commandbus.go's `commandBusBackendFromEnv`), as a
      faster, cluster-less failure: `helm template`/`--dry-run` catches it
      before a pod ever crash-loops. Two different failure points by
      design (D-13 does not have the chart call the manager, or the
      reverse), so the wording is this chart's own, not imported.

IT READS NO CLUSTER, so it protects a GitOps render exactly as it protects
an interactive one — same posture as `agentops.stateStoreGuard` above. */ -}}
{{- define "agentops.commandBusGuard" -}}
{{- $backend := include "agentops.commandBusBackend" . -}}
{{- if not (has $backend (list "memory" "nats")) -}}
{{- fail (printf "commandBus.backend=%q is not a known command bus backend (known: memory, nats)" $backend) -}}
{{- end -}}
{{- if eq $backend "memory" -}}
{{- $replicas := int (include "agentops.managerReplicas" .) -}}
{{- if gt $replicas 1 -}}
{{- fail (printf "commandBus.backend=memory is refused with replicas=%d: the memory backend keeps its tasks in one process's heap, invisible to every other replica. Set commandBus.backend to nats for a multi-replica install, or replicas to 1." $replicas) -}}
{{- end -}}
{{- else -}}
{{- $nats := (.Values.commandBus | default dict).nats | default dict -}}
{{- $url := $nats.url | default "" -}}
{{- $urlSet := ne $url "" -}}
{{- $bundleEnabled := eq (include "agentops.commandBusNatsBundleEnabled" .) "true" -}}
{{- if and $urlSet $bundleEnabled -}}
{{- fail (printf "commandBus.backend=nats needs exactly one of a rendered bundle or commandBus.nats.url: both commandBus.nats.url=%q and the bundle (commandBus.nats.enabled=true) are set. Set commandBus.nats.enabled: false to use the URL, or clear commandBus.nats.url to use the bundle." $url) -}}
{{- end -}}
{{- if and (not $urlSet) (not $bundleEnabled) (ne (include "agentops.commandBusNatsShared" .) "true") -}}
{{- fail "commandBus.backend=nats needs exactly one of a rendered bundle or commandBus.nats.url: commandBus.nats.enabled=false and commandBus.nats.url is empty, so neither is set. Set one of them." -}}
{{- end -}}
{{- if $urlSet -}}
{{- $auth := $nats.auth | default dict -}}
{{- if not (or $auth.user $auth.password $auth.existingSecret) -}}
{{- fail (printf "commandBus.nats.url=%q needs its own credential: set commandBus.nats.auth.user and .password, or commandBus.nats.auth.existingSecret." $url) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* THE DEFAULT-RUNTIME GUARD.

`default` is the name a Pipeline declaring no `runtimeRef` resolves to. WHERE
NOTHING ANSWERS TO IT AND A ROUTE STILL RESOLVES TO IT, THE RENDER FAILS,
naming the missing runtime and the routes that needed it.

THIS REPLACES THE RULE THAT THE PARENT ALWAYS RENDERS `default`. That rule was
what guaranteed a bundle-free install could execute, and it cannot survive the
runtime shipping in a bundle an operator may turn off. Failing is the honest
replacement: the alternative is conversations reaching `Pending` forever with
the reason in the manager's log and nowhere an operator looks.

IT READS NO CLUSTER, so it protects a GitOps render exactly as it protects an
interactive one — unlike the claim-rename guard, whose `lookup` is blind
without one.

Routes naming their own runtime need no default, so the check is conditional on
something actually resolving to that name. */ -}}
{{- define "agentops.defaultRuntimeGuard" -}}
{{- $root := . -}}
{{- $declared := fromYamlArray (include "agentops.declaredRuntimes" .) -}}
{{- $names := list -}}
{{- range $rt := $declared -}}
{{- $names = append $names ($rt.name | default "") -}}
{{- end -}}
{{- if $declared -}}{{- $names = append $names "default" -}}{{- end -}}
{{- /* WHICH RUNTIME IS `default` IS DECIDED BY agentops.defaultRuntimeEntry, and the
parent renders a CR of that name from it. So `default` is missing only when NOTHING
is declared at all — or when the flag was set twice, which is refused first. */ -}}
{{- $flagged := list -}}
{{- range $rt := $declared -}}{{- if $rt.default -}}{{- $flagged = append $flagged $rt.name -}}{{- end -}}{{- end -}}
{{- if gt (len $flagged) 1 -}}
{{- fail (printf "%d runtimes are flagged `default: true` (%s), and only one can answer to that name. Flag one, or none — with none flagged the first configured runtime is the default." (len $flagged) (join ", " $flagged)) -}}
{{- end -}}
{{- if and (not (has "default" $names)) (eq (len $names) 0) -}}
{{- $needing := list -}}
{{- range $p := (.Values.pipelines | default list) -}}
{{- if not $p.runtimeRef -}}
{{- $needing = append $needing (printf "pipelines[%s]" ($p.name | default "<unnamed>")) -}}
{{- end -}}
{{- end -}}
{{- /* BUNDLE-SHIPPED ROUTES RESOLVE TO `default` TOO, and they are the case
this guard exists for: demo mode ships one, and an install that turns off the
runtime bundle would otherwise get a working-looking render whose conversations
never execute.

A bundle helper needs a SUBCHART context, which is the dict below — the
parent's globals plus that bundle's values. Same technique NOTES.txt uses to
report the wiring, and for the same reason: re-deriving through the bundle's own
helper is what stops this drifting from what actually rendered.

A route is counted only where it ACTUALLY RENDERS — re-derived through the same
helper the bundle uses — and where BOTH its bundle-level `pipelines.runtimeRef`
and its own are empty. An install that names a runtime on every route is not
failed for a default it does not use, and a route that does not render is not
named in a failure about routes. */ -}}
{{- /* `gated` marks a bundle whose Chart.yaml `condition:` is `<key>.enabled`.
Helm does not PARSE a disabled subchart's templates, so its named helpers do not
exist and calling one is a render error rather than a false answer. The
Kubernetes bundle carries no condition — it turns on by `enabled` OR demo mode,
which a Helm condition cannot express — so its helpers are always loaded. */ -}}
{{- range $b := list
      (dict "key" "kubernetes" "helper" "kubernetes.wiringActive" "gated" false "routes" (dict "observe" "kubernetes.observePipelineEnabled" "admin" "kubernetes.adminPipelineEnabled"))
      (dict "key" "home-assistant" "helper" "home-assistant.wiringActive" "gated" true "routes" (dict "control" "home-assistant.userProfileEnabled" "ops" "home-assistant.opsProfileEnabled"))
      (dict "key" "prometheus" "helper" "prometheus.wiringActive" "gated" true "routes" dict)
      (dict "key" "pulse" "helper" "pulse.wiringActive" "gated" true "routes" (dict "observer" "pulse.observerRouteEnabled" "operator" "pulse.operatorRouteEnabled")) -}}
{{- $bv := index $root.Values $b.key -}}
{{- if and $bv (or (not $b.gated) $bv.enabled) -}}
{{- $ctx := dict "Values" (merge (deepCopy $bv) (dict "global" $root.Values.global)) "Release" $root.Release "Chart" $root.Chart -}}
{{- if include $b.helper $ctx -}}
{{- $bundleRef := dig "pipelines" "runtimeRef" "" $bv -}}
{{- if not $bundleRef -}}
{{- if $b.routes -}}
{{- range $r, $rh := $b.routes -}}
{{- if and (include $rh $ctx) (not (dig "pipelines" $r "runtimeRef" "" $bv)) -}}
{{- $needing = append $needing (printf "%s.pipelines.%s" $b.key $r) -}}
{{- end -}}
{{- end -}}
{{- else -}}
{{- $needing = append $needing (printf "%s.pipelines" $b.key) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $needing -}}
{{- fail (printf "No AgentRuntime named \"default\" is declared in this release, and %d route(s) resolve to it: %s. A Pipeline naming no runtimeRef falls back to the runtime named `default`, so these routes would create conversations that never execute — Pending forever, with the reason in the manager's log and nowhere you look. Declare one under the top-level `runtimes:` (an entry naming only its `name` inherits every value from global.agentops.runtimeDefaults), or enable a runtime bundle — the first one configured becomes `default`, or the one flagged `default: true`. Or give each route above its own `runtimeRef`. Declared runtimes: %s" (len $needing) (join ", " $needing) (ternary "(none)" (join ", " $names) (eq (len $names) 0))) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /* ONE RUNTIME'S OBJECTS — its credential Secret, where a token was supplied,
and its AgentRuntime CR.

SHARED, because a bundle may ship a runtime and two renderers would be two
places for the CR's shape to drift. Call with `(dict "root" $ "entry" <entry>)`.

IT RENDERS NO VOLUME. Persistence is WIRING and lives on the Pipeline; the
release-wide claims reach conversations through the manager's bootstrap
configuration, not through this CR. */ -}}
{{- define "agentops.renderRuntime" -}}
{{- $root := .root -}}
{{- $rt := fromYaml (include "agentops.mergedRuntime" .) -}}
{{- $name := $rt.name | required "every entry in `runtimes:` needs a name — it is what a Pipeline's spec.runtimeRef refers to, and `default` is the one a route naming none resolves to" -}}
{{- $cred := $rt.credentialsSecret | default dict -}}
{{- if and $cred.token (not $rt.defaultOf) }}
---
# Created because this runtime supplied a credential token, so the agent's
# credential is provisioned with the release instead of being a prerequisite
# someone has to remember. The AgentRuntime below references it by NAME only —
# the manager reads no Secrets, the kubelet resolves it.
apiVersion: v1
kind: Secret
metadata:
  name: {{ $cred.name }}
  # The CONVERSATIONS namespace: the runtime pod that resolves it runs there,
  # and the kubelet reads a Secret only from its own pod's namespace.
  namespace: {{ include "agentops.conversationNamespace" $root }}
  labels:
    app.kubernetes.io/name: agentops-runtime
type: Opaque
stringData:
  {{ $cred.key }}: {{ $cred.token | quote }}
{{- end }}
---
apiVersion: agentops.dev/v1alpha1
kind: AgentRuntime
metadata:
  name: {{ $name }}
  namespace: {{ $root.Release.Namespace }}
  labels:
    app.kubernetes.io/name: agentops-runtime
  {{- with $rt.defaultOf }}
  # THE DEFAULT: a copy of the runtime named below, rendered by the parent so a
  # route naming no runtimeRef has a CR of this name to resolve to. Which one is
  # copied is `default: true` on that runtime, or the first configured.
  annotations:
    agentops.dev/default-of: {{ . | quote }}
  {{- end }}
spec:
  # Display only: how this runtime is recognised in a chat command menu or the
  # console's typeahead. Nothing routes on it. Unconditional, with its own
  # fallback. Every bundle-shipped runtime sets `fallbackIcon` to its
  # own D-8 identity, so clearing its override still renders THAT, never the
  # AgentRuntime kind default — the kind default is reserved for a runtime the
  # release itself declared under `runtimes:` (entity-icons D-8).
  icon: {{ $rt.icon | default ($rt.fallbackIcon | default "aops:agent-runtime") | quote }}
  image: {{ $rt.image | required (printf "runtime %q declares no image, and global.agentops.runtimeDefaults.image is empty — a runtime with no image is a CR the API server refuses" $name) | quote }}
  # The agent's security identity — its RBAC IS its power. A REFERENCE: this
  # chart renders only its own floor account, never the one named here.
  serviceAccountName: {{ $rt.serviceAccountName | default (include "agentops.floorServiceAccount" $root) }}
  # BACKEND SHAPE, never placement — whether this runtime's backend keeps
  # context on a disk at all, which is what lets the manager say up front
  # whether continuity is possible rather than failing a follow-up for a volume
  # this runtime never needed.
  contextStorage: {{ $rt.contextStorage | default "volume" }}
  # WRITTEN OUT, never omitted: the CRD carries a structural default of 10, so
  # an omitted field is not "unset" — the API server stores 10 and the manager,
  # which prefers any non-zero spec value over its own bootstrap default, would
  # silently ignore what the release configured. Omitting it looked correct in
  # the rendered manifest and was wrong in the stored object.
  idleTtlMinutes: {{ $rt.idleTtlMinutes | default 10 }}
  {{- with $rt.nodeSelector }}
  nodeSelector:
{{ toYaml . | indent 4 }}
  {{- end }}
  # THIS CR DECLARES NO VOLUME, and that is the shape rather than an omission.
  # A runtime is an ENGINE — an image and its pod-level defaults. WHERE a
  # route's conversations keep their state is the ROUTE's decision, declared on
  # `Pipeline.spec.persistence` beside the tools it grants and the identity it
  # executes under; a route binding neither takes the release-wide claims, which
  # reach the manager as its bootstrap configuration (deployment.yaml's
  # CONTEXT_PVC / WORKSPACE_PVC). Nothing restates a claim name.
  {{- with (($rt.contextSync | default dict).paths) }}
  # CONTEXT SYNC: declared by the RUNTIME, because only it knows where its
  # backend keeps context. Absent means the context volume is mounted directly and
  # no sidecar is built — today's behaviour, so an existing install upgrades
  # with no migration.
  contextSync:
    paths:
{{ toYaml . | indent 6 }}
    {{- with $rt.contextSync.exclude }}
    exclude:
{{ toYaml . | indent 6 }}
    {{- end }}
    interval: {{ $rt.contextSync.interval | quote }}
    retain: {{ $rt.contextSync.retain }}
  {{- end }}
  {{- if (($rt.egressMediation | default dict).enabled) }}
  # EGRESS MEDIATION: declared by the RUNTIME, because enabling it changes what
  # the pod may do at startup — it adds a privileged init container, which a
  # namespace under `restricted` Pod Security admission will refuse. ON by
  # default; a runtime declares `egressMediation.enabled: false` to decline it,
  # and then its pods carry nothing extra at all.
  egressMediation:
    # ALWAYS rendered, never an empty mapping: an empty stanza is null to the
    # API server, and null means ABSENT — which would read as "mediation off"
    # on an install that just asked for it, silently.
    port: {{ $rt.egressMediation.port | default 15001 }}
    {{- with $rt.egressMediation.excludePorts }}
    # Every port here is reachable by the agent UNMEDIATED.
    excludePorts:
{{ toYaml . | indent 6 }}
    {{- end }}
    {{- with $rt.egressMediation.resources }}
    resources:
{{ toYaml . | indent 6 }}
    {{- end }}
  {{- end }}
  {{- with $rt.resources }}
  resources:
{{ toYaml . | indent 4 }}
  {{- end }}
  {{- with $rt.env }}
  env:
{{ toYaml . | indent 4 }}
  {{- end }}
  {{- if $cred.name }}
  {{- if $rt.env }}
  {{- fail (printf "runtime %q sets both `env` and `credentialsSecret`; state the credential as one more `env` entry instead" $name) }}
  {{- end }}
  env:
    - name: {{ $cred.envName }}
      valueFrom:
        secretKeyRef:
          name: {{ $cred.name }}
          key: {{ $cred.key }}
  {{- end }}
{{- end -}}

{{- /* THE ACTING GRANT — cluster-scoped, in two lists.

  agentops.runtimeReadRules   -> what an agent may see
  agentops.runtimeWriteRules  -> what it may change, gated by allowPodExecution

BOTH ARE CLUSTER-WIDE, INCLUDING THIS RELEASE'S OWN NAMESPACE. That is a
deliberate choice, and what makes it defensible is what is NOT here:

  * `agentops.dev` IS NEVER GRANTED, in any rule, so Conversations, Pipelines
    and profiles are unreadable everywhere. RBAC is deny-by-default and nothing
    below names that group.
  * `secrets` is never granted either.
  * No component in this release logs message content, so the pod logs an agent
    can read carry no conversation text.

What an agent therefore sees in the operator's own namespace is pod names and
specs (credentials are `valueFrom` references, not values), Services, events and
the compiled MCP ConfigMaps. None of it is sensitive.

WHAT IT COSTS, AND IT IS REAL: an agent can delete or patch workloads in this
namespace too — the manager, the adapters, the MCP servers. It can restart its
own supervisor. NOTES.txt says so at install time.

THE ALTERNATIVE WAS 224 OBJECTS. Namespaced Roles were tried: RBAC cannot say
"everywhere except", so bounding reads meant an allow-list, one binding per
namespace per account, and a new namespace invisible to the agent until someone
edited values and redeployed. The maintenance was worse than the exposure.

FOUR RULES THE READ LIST MUST KEEP, each of which is how such a role usually
fails:

  1. NO VERB ON `secrets`. Not get, not list, not watch. The manager itself
     holds none — everything secret-shaped compiles to `valueFrom` and the
     kubelet resolves it — and the component running untrusted model output must
     not out-rank the component orchestrating it.
  2. NO `*` in `resources` or `apiGroups`. A wildcard reaches Secrets without
     naming them, which is how a role passes review and fails its purpose.
  3. NO `escalate` or `bind` on rbac.authorization.k8s.io, or the role widens
     itself and rule 1 becomes advisory.
  4. NO write on rbac or CRDs, and NO read of `clusterroles` — that listing is a
     map of every identity in the install and which one is worth attacking.
     Namespaced `roles` stay readable so an agent can explain a Forbidden.

The WRITE list mirrors what the `k8s-admin` toolset advertises, so the allowlist
and the grant agree. A toolset promising a tool while RBAC refuses it is worse
than either wall alone: the agent reports a Forbidden for something it was told
it could do, and the operator debugs the wrong layer. That shipped once — four
of k8s-admin's six tools 403'd on a live cluster.

Shared with kubernetes's MCP server, exactly as agentops.runtimeRbacMode is, so
the two walls cannot drift into disagreeing about what `full` means. */ -}}
{{- define "agentops.runtimeReadRules" -}}
- apiGroups: [""]
  resources: ["pods", "pods/log", "pods/status", "services", "endpoints", "configmaps",
              "persistentvolumeclaims", "persistentvolumes", "namespaces", "nodes",
              "nodes/status", "events", "serviceaccounts", "replicationcontrollers",
              "limitranges", "resourcequotas"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["apps"]
  resources: ["deployments", "replicasets", "statefulsets", "daemonsets", "controllerrevisions"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["batch"]
  resources: ["jobs", "cronjobs"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["networking.k8s.io"]
  resources: ["ingresses", "networkpolicies", "ingressclasses"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["policy"]
  resources: ["poddisruptionbudgets"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["autoscaling"]
  resources: ["horizontalpodautoscalers"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["storage.k8s.io"]
  resources: ["storageclasses", "volumeattachments", "csidrivers", "csinodes"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["discovery.k8s.io"]
  resources: ["endpointslices"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["events.k8s.io"]
  resources: ["events"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["apiextensions.k8s.io"]
  resources: ["customresourcedefinitions"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["metrics.k8s.io"]
  resources: ["nodes", "pods"]
  verbs: ["get", "list"]
# THE KUBELET's own endpoints, reached through the API server. `nodes_log` and
# `nodes_stats_summary` need this and nothing else provides it — they worked
# before only because this account held cluster-admin. Broader than the reads
# around it, and named so that is a decision rather than an accident.
- apiGroups: [""]
  resources: ["nodes/proxy"]
  verbs: ["get"]
# NAMESPACED RBAC ONLY, so an agent can explain a Forbidden. `clusterroles` is
# deliberately absent: it maps every identity in the install.
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["roles", "rolebindings"]
  verbs: ["get", "list", "watch"]
{{- end -}}

{{- define "agentops.runtimeWriteRules" -}}
{{- $podExec := eq (include "agentops.runtimePodExecutionAllowed" .) "true" -}}
# Restart a pod by deleting it, evict one the way a drain does, and cordon a
# node. None of these reads anything, so all are unconditional.
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["delete"]
- apiGroups: [""]
  resources: ["pods/eviction"]
  verbs: ["create"]
- apiGroups: [""]
  resources: ["nodes"]
  verbs: ["patch"]
{{- if $podExec }}
# GATED — global.agentops.runtime.allowPodExecution. `pods_run` and `pods_exec`,
# and `patch` on a pod, are each a way to read any Secret in the namespace
# without ever asking the API server. See the helper above.
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["create", "patch"]
- apiGroups: [""]
  resources: ["pods/exec"]
  verbs: ["create"]
{{- end }}
# Delete a workload unconditionally — it produces no pod spec and reads nothing.
- apiGroups: ["apps"]
  resources: ["deployments", "statefulsets", "daemonsets", "replicasets"]
  verbs: ["delete"]
- apiGroups: ["batch"]
  resources: ["jobs", "cronjobs"]
  verbs: ["delete"]
{{- if $podExec }}
# GATED for the same reason: creating or editing a workload writes a POD SPEC,
# and a pod spec can mount any Secret in its namespace. Gating `pods: create`
# and leaving this open would close nothing.
- apiGroups: ["apps"]
  resources: ["deployments", "statefulsets", "daemonsets", "replicasets"]
  verbs: ["create", "update", "patch"]
- apiGroups: ["batch"]
  resources: ["jobs", "cronjobs"]
  verbs: ["create", "update", "patch"]
- apiGroups: [""]
  resources: ["serviceaccounts", "replicationcontrollers"]
  verbs: ["create", "update", "patch", "delete"]
{{- end }}
# Scale. The subresource is named on its own so that scaling does not require
# the broader update above on installs that trim this list.
- apiGroups: ["apps"]
  resources: ["deployments/scale", "statefulsets/scale", "replicasets/scale"]
  verbs: ["get", "update", "patch"]
# These produce no pod and mount no Secret, so they are ungated: fixing a
# ConfigMap, a Service or an Ingress is most of what an operator is asked for.
- apiGroups: [""]
  resources: ["configmaps", "services", "persistentvolumeclaims",
              "limitranges", "resourcequotas"]
  verbs: ["create", "update", "patch", "delete"]
- apiGroups: ["networking.k8s.io"]
  resources: ["ingresses", "networkpolicies"]
  verbs: ["create", "update", "patch", "delete"]
- apiGroups: ["policy"]
  resources: ["poddisruptionbudgets"]
  verbs: ["create", "update", "patch", "delete"]
- apiGroups: ["autoscaling"]
  resources: ["horizontalpodautoscalers"]
  verbs: ["create", "update", "patch", "delete"]
{{- end -}}

{{- /*
THE ONE-TIME MIGRATION GUARD for a chart-generated credential.

A generated Secret now leaves the release manifest on upgrade, retained by
`helm.sh/resource-policy: keep`. Helm reads that annotation off the LIVE object,
not off the manifest that is dropping it — so a Secret created by an earlier
chart, which carries no annotation, is DELETED by the first upgrade that stops
rendering it. Verified against helm v4: unannotated + dropped = gone.

Deleting the console token signs every browser out; deleting the adapter master
token 401s every adapter at once. So the upgrade is REFUSED, naming the one
command that makes it safe, rather than silently destroying the credential this
whole mechanism exists to hold still.

Fires at most once per install, and only where it can act: on a real upgrade,
where `lookup` sees the cluster. A cluster-less renderer prunes nothing, so a
silent guard there is correct.
*/ -}}
{{- define "agentops.generatedSecretGuard" -}}
{{- $root := .root -}}
{{- if and (not .explicit) (not $root.Release.IsInstall) .existingVal -}}
{{- $ann := (.existing.metadata).annotations | default dict -}}
{{- if ne (index $ann "helm.sh/resource-policy" | default "") "keep" -}}
{{- $settingLine := "" -}}
{{- if .setting -}}
{{- $settingLine = printf "\n\nOr take the credential under release management instead by setting %s to its current value." .setting -}}
{{- end -}}
{{- fail (printf "Secret %q in namespace %q holds a chart-generated credential that this chart version no longer renders on upgrade. Helm reads helm.sh/resource-policy off the live object, so dropping it from the manifest DELETES it — and with it every session or adapter credential derived from key %q. Annotate it once, then upgrade again:\n\n  kubectl -n %s annotate secret %s helm.sh/resource-policy=keep%s" .name $root.Release.Namespace .key $root.Release.Namespace .name $settingLine) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /*
Tells a render with real cluster access apart from one without — the
other half of the same problem `agentops.generatedSecretGuard` names.
`lookup` of ANYTHING returns empty on a renderer with no cluster (`helm
template`, CI, a GitOps repo-server that never holds credentials), so an
empty result for the Secret itself never proves it is missing.

PROBES `kube-system`, NEVER `.Release.Namespace`. Helm renders every
template before it creates anything, so on a fresh `helm install
--create-namespace` into a namespace that does not exist yet, THIS
release's own namespace is not there yet either — `lookup` of it returns
empty on a fully connected install, which would misread as "no cluster".
Verified live: installing into a namespace created by that same command
reports connected=false for the release's own namespace and connected=true
for `kube-system`, every real cluster's one namespace guaranteed to exist
independently of this release's lifecycle.

This is what lets a generated-secret template mint on a REAL upgrade, not
only a fresh install — closing the gap that otherwise makes every adopter
retrofit a new generated credential by pinning one explicitly or
reinstalling the release.
*/ -}}
{{- define "agentops.clusterConnected" -}}
{{- if lookup "v1" "Namespace" "" "kube-system" -}}true{{- else -}}false{{- end -}}
{{- end -}}

{{- /*
THE STORAGE CLASS CONVENTION, implemented once for both claims.

| Value | Renders |
|---|---|
| undefined or empty | no field — the cluster's default provisioner |
| `-` | `storageClassName: ""` — no class, bind to a pre-created volume |
| a name | that class |

The `-` case is the whole reason this helper exists. Binding a claim to a
pre-created PersistentVolume requires an EXPLICIT empty storage class: an ABSENT
field is filled in by the admission plugin from the cluster's default
StorageClass, which then provisions a second volume and leaves the operator's
untouched. Before this there was no spelling of "no storage class" at all.

`-` is the magic string prometheus-community, Bitnami and most charts already
use, taken deliberately rather than invented: an operator arriving from any of
them already knows it. It is ADDITIVE — empty keeps meaning "default
provisioner", exactly as this chart's own shipped `storageClassName: ""` always
has, so no existing install changes behaviour.

Call with the volume's values block; emits nothing at all when there is no
class to state.
*/ -}}
{{- /*
THE ACCESS MODE, AND WHY DEMO MODE ANSWERS IT DIFFERENTLY.

`ReadWriteMany` is right for a real install: runtime pods land wherever the
scheduler puts them, and every one of them mounts the context volume, so a claim
only one node can attach pins the whole install to that node.

**IT IS WRONG FOR THE ONE-FLAG DEMO, AND THAT COST AN ADOPTER THE PRODUCT.**
`local-path` — which rancher-desktop, k3d, kind and minikube all ship as the
ONLY class — supports RWO and RWOP alone and REFUSES an RWX claim outright:

  failed to provision volume with StorageClass "local-path":
  NodePath only supports ReadWriteOnce and ReadWriteOncePod (1.22+) access modes

The claim sits `Pending`, no runtime pod is ever created, and the conversation
waits forever. Getting started documented the workaround
(`persistence.context.enabled=false`) — which trades the demo's memory away for
a storage detail the reader has no reason to have read first.

- **It is not about node COUNT.** Any cluster whose only provisioner is RWO-only
  hits it, and a single-node cluster with an RWX provisioner never does.
- **RWO is CORRECT under demo rather than merely tolerable.** Kubernetes lets
  many pods share an RWO volume on ONE node, and the volume's node affinity is
  what puts them there — so the default cap of five concurrent conversations
  still holds, on a laptop and on a demo running against a real cluster alike.
- **PERSISTENCE STAYS ON.** The fix a reader would otherwise apply turns it off,
  which is the opposite of what a demo should show.

**AN EXPLICIT VALUE ALWAYS WINS**, which is why the shipped default is EMPTY
rather than a mode: an empty list is the one thing a chart can tell apart from a
typed one, so "the chart decides" is expressible and an operator who typed
`ReadWriteMany` under demo mode still gets it.

Call with the volume's values block plus the root.
*/ -}}
{{- define "agentops.accessModes" -}}
{{- $modes := .volume.accessModes | default (list) -}}
{{- if $modes -}}
{{ toYaml $modes }}
{{- else if .root.Values.global.demo.enabled -}}
- ReadWriteOnce
{{- else -}}
- ReadWriteMany
{{- end -}}
{{- end -}}

{{- /* THE MANAGER'S REPLICA COUNT. An explicit `replicas` wins, else 1 under
`global.demo.enabled` (a demo is one node and the second replica's required
anti-affinity would sit Pending), else 2. */ -}}
{{- define "agentops.managerReplicas" -}}
{{- if not (kindIs "invalid" .Values.replicas) -}}
{{- int .Values.replicas -}}
{{- else if .Values.global.demo.enabled -}}
1
{{- else -}}
2
{{- end -}}
{{- end -}}

{{- /* THE STATE-STORE NATS SERVER'S REPLICA COUNT, same rule: explicit wins,
else 1 under demo mode, else 3. */ -}}
{{- define "agentops.natsReplicas" -}}
{{- if not (kindIs "invalid" .Values.nats.replicas) -}}
{{- int .Values.nats.replicas -}}
{{- else if .Values.global.demo.enabled -}}
1
{{- else -}}
3
{{- end -}}
{{- end -}}

{{- /* HOW MANY SERVERS KEEP A COPY OF EACH STREAM, the state store's and, on the
shared server, the command bus's. Independent of the pod count: explicit wins,
else 1 under demo mode, else 3. */ -}}
{{- define "agentops.natsStorageReplicas" -}}
{{- if not (kindIs "invalid" .Values.nats.storageReplicas) -}}
{{- int .Values.nats.storageReplicas -}}
{{- else if .Values.global.demo.enabled -}}
1
{{- else -}}
3
{{- end -}}
{{- end -}}

{{- /* THE REPLICA COUNT THE COMMAND BUS'S BUCKETS ARE CREATED WITH — that of
the server it connects to. Empty for an external `commandBus.nats.url`, where
the chart cannot know and the manager keeps its own default. */ -}}
{{- define "agentops.commandBusReplicas" -}}
{{- if eq (include "agentops.commandBusNatsShared" .) "true" -}}
{{- include "agentops.natsStorageReplicas" . -}}
{{- else if eq (include "agentops.commandBusNatsBundleEnabled" .) "true" -}}
{{- int (((.Values.commandBus | default dict).nats | default dict).replicas | default 3) -}}
{{- end -}}
{{- end -}}

{{- define "agentops.storageClassName" -}}
{{- $sc := .storageClassName | default "" -}}
{{- if eq $sc "-" }}
  storageClassName: ""
{{- else if $sc }}
  storageClassName: {{ $sc | quote }}
{{- end -}}
{{- end -}}

{{- /*
THE CONTEXT CLAIM RENAME GUARD.

`agentops-home` became `agentops-context` with the volume's name, and NOTHING
COPIES A VOLUME. An upgrade that adopted the new default unremarked would
provision a second, empty claim and every conversation in the install would
answer without its context while every signal reported success — which is worse
than a failed upgrade in the one way that matters: a failed upgrade is
recoverable.

So the render is REFUSED, naming the one values line that fixes it. Same
technique as `agentops.generatedSecretGuard`, against the same class of problem.

THE LIMITATION, NAMED: `lookup` returns empty on any renderer without a cluster
— `helm template`, CI, a GitOps controller — so an Argo install upgrades
straight past this. `docs/CHANGELOG.md` is written as if it is the only warning
that arrives, because for those installs it is.
*/ -}}
{{- define "agentops.contextClaimRenameGuard" -}}
{{- $root := .root -}}
{{- $ctx := $root.Values.persistence.context -}}
{{- $resolved := $ctx.existingClaim | default $ctx.name -}}
{{- /* split-conversation-namespace: a claim this chart renders now lands in
the CONVERSATIONS namespace, not the release namespace — so the NEW name is
looked up there. The OLD name is still looked up in the RELEASE namespace:
an `agentops-home` claim can only predate this split (every namespace was
one, then), so that is where an upgrade still finds it. */ -}}
{{- $convNS := include "agentops.conversationNamespace" $root -}}
{{- if and (not $root.Release.IsInstall) $ctx.enabled (or (ne $resolved "agentops-home") (ne $convNS $root.Release.Namespace)) -}}
{{- if lookup "v1" "PersistentVolumeClaim" $root.Release.Namespace "agentops-home" -}}
{{- if not (lookup "v1" "PersistentVolumeClaim" $convNS $resolved) -}}
{{- fail (printf "PersistentVolumeClaim \"agentops-home\" exists in namespace %q and this chart version no longer renders it: the context volume's claim is now %q, rendered in namespace %q (a rename and, in a split release, a move). Nothing copies a volume, so upgrading as-is would provision a second, EMPTY claim and every conversation in this install would answer without its accumulated context while every signal reported success. EITHER way the volume must move into the conversations namespace, because a claim cannot cross namespaces. Retain the PV, clear its claimRef and delete the old claim. THEN either set persistence.context.existingClaim: agentops-home and create that claim in the conversations namespace bound to the PV, OR set persistence.context.volumeName to the PV and let the chart render the claim under the new name. MATCH ITS STORAGE CLASS: a PV that was dynamically provisioned KEEPS its class, and a claim requesting a different one is refused with VolumeMismatch, so set persistence.context.storageClassName to that class. Only a statically created PV with no class takes \"-\"." $root.Release.Namespace $resolved $convNS) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- /*
THE RETIRED PERSISTENCE KEYS GUARD.

The `persistence` block moved wholesale under `persistence.context`. A values
file still supplying the flat keys would be SILENTLY IGNORED — and the worst
case is the quiet one: `persistence.enabled: false`, written by an operator
whose cluster has no RWX provisioner, becomes a provisioned claim that sits
Pending and no runtime pod ever schedules behind.

This one needs no cluster, so unlike the rename guard it fires under
`helm template`, in CI and under a GitOps controller too.
*/ -}}
{{/*
agentops.retiredRuntimeKeysGuard — every values key this restructure deleted,
failing the render and NAMING its replacement.

HELM REPORTS NO UNREAD VALUES KEY, so the alternative is silence, and the quiet
outcomes here are the expensive ones:

  * `runtime.image` left in a values file renders the DEFAULT image while every
    signal reports success.
  * `global.agentops.runtime.rbacMode: full` left behind grants nothing at all
    now, so an install that believed it had an acting agent has an inert one.
    The per-account `rbacMode` is the same story and is refused in
    `runtime-rbac.yaml`, where the entry is read.
  * `kubernetes.enabled: true` left behind renders NOTHING, indistinguishable
    from an operator who meant to leave the bundle off.

It needs NO CLUSTER, so unlike the claim-rename guard it also protects a GitOps
install and a CI render.
*/}}
{{- define "agentops.retiredRuntimeKeysGuard" -}}
{{- $v := .Values -}}
{{- $g := dig "agentops" dict (.Values.global | default dict) -}}
{{- $bad := list -}}
{{- if hasKey $v "runtimeIdleTtlMinutes" -}}
{{- $bad = append $bad "runtimeIdleTtlMinutes -> global.agentops.runtimeDefaults.idleTtlMinutes. It moved for the same reason `resources` did: a bundle-shipped runtime cannot read a parent-scope value, so it rendered an EMPTY field and the CRD's structural default of 10 silently replaced the release's setting" -}}
{{- end -}}
{{- if hasKey $v "runtime" -}}
{{- $bad = append $bad "runtime.* -> the block SPLIT IN TWO: what every runtime inherits is global.agentops.runtimeDefaults, and the runtimes that EXIST are the top-level `runtimes:` list, each stating only what differs. `runtime.enabled: false` becomes `runtimes: []`" -}}
{{- end -}}
{{- if hasKey $g "runtime" -}}
{{- $r := index $g "runtime" -}}
{{- if hasKey $r "rbacMode" -}}
{{- $bad = append $bad "global.agentops.runtime.rbacMode -> DELETED, with no replacement and no alias. There is no preset posture at ANY level: the default is NO permissions, and an install wanting more declares an account under rbac.runtime.serviceAccounts STATING ITS RULES (clusterRoles / bindClusterRoles / namespaced) and NAMES it on the routes that need it. There is no per-account `rbacMode` either — that was the same preset one level down. Start from agentops.runtimeReadRules / runtimeWriteRules in chart/templates/_helpers.tpl and paste what you want" -}}
{{- end -}}
{{- if hasKey $r "serviceAccountName" -}}
{{- $bad = append $bad "global.agentops.runtime.serviceAccountName -> global.agentops.runtimeDefaults.serviceAccountName. It is now a REFERENCE this chart does not create, and its default is the floor account the chart always renders" -}}
{{- end -}}
{{- if hasKey $r "allowPodExecution" -}}
{{- $bad = append $bad "global.agentops.runtime.allowPodExecution -> global.agentops.runtimeDefaults.allowPodExecution" -}}
{{- end -}}
{{- end -}}
{{- /* THE VENDOR'S KEYS LEFT IN THE RELEASE-WIDE DEFAULTS. Not silently
ignored — WORSE: they still merge into EVERY runtime, so one vendor's image
reference and one vendor's environment variable reach a backend that is not that
vendor. That is the exact condition extracting the `claude` bundle was meant to
end, and it looks like a working install right up to the first run. */ -}}
{{- $rdef := dig "agentops" "runtimeDefaults" dict (.Values.global | default dict) -}}
{{- if hasKey $rdef "image" -}}
{{- $bad = append $bad "global.agentops.runtimeDefaults.image -> the bundle or entry that ships that VENDOR. The reference runtime's is `claude.image`; another backend states its own on its `runtimes:` entry. The release-wide defaults carry no image, because an image cannot be stated without naming a vendor and every runtime inherits this block" -}}
{{- end -}}
{{- if hasKey $rdef "credentialsSecret" -}}
{{- $bad = append $bad "global.agentops.runtimeDefaults.credentialsSecret -> the bundle or entry that ships that VENDOR. The reference runtime's is `claude.credentialsSecret` (set `.token` and the Secret is created with the release). A key and an env var name one vendor, and left here they reach every runtime — including one that reads neither" -}}
{{- end -}}
{{- /* THE ADAPTER FIELD THAT BECAME AN IDENTITY. Silently dropping a
`kubernetesAccess: true` would UNMOUNT a token the adapter's own code depends on,
and that surfaces as an error inside the adapter rather than at the values file
that caused it. */ -}}
{{- range $k := list "signalAdapters" "channelAdapters" -}}
{{- range $e := (index $v $k | default list) -}}
{{- if hasKey $e "kubernetesAccess" -}}
{{- $bad = append $bad (printf "%s[].kubernetesAccess -> serviceAccountName. An adapter NAMES the account it runs as, and naming one is what mounts its token — the two were always one decision. The chart that grants an adapter renders that account beside the grant; naming none means the release floor, denied every verb" $k) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $rr := dig "runtime" dict (.Values.rbac | default dict) -}}
{{- range $k := list "clusterRoles" "bindClusterRoles" "namespaced" -}}
{{- if hasKey $rr $k -}}
{{- $bad = append $bad (printf "rbac.runtime.%s -> moved ONTO an account. These added to the account the deleted release-wide mode rendered, and that account is gone; declare the account under rbac.runtime.serviceAccounts and put `%s` on the entry, where it is now the ONLY way an account is granted anything" $k $k) -}}
{{- end -}}
{{- end -}}
{{- range $pair := list (list "k8s-bundle" "kubernetes") (list "ha-bundle" "home-assistant") (list "prometheus-bundle" "prometheus") (list "telegram-bundle" "telegram") (list "vm-bundle" "prometheus") -}}
{{- if hasKey $v (index $pair 0) -}}
{{- $bad = append $bad (printf "`%s:` -> `%s:`. Every subchart is now named for the SYSTEM it integrates, with no suffix. Restate every value under the new key" (index $pair 0) (index $pair 1)) -}}
{{- end -}}
{{- end -}}
{{- if $bad -}}
{{- fail (printf "These values keys are RETIRED and are no longer read:\n\n  - %s\n\nSee docs/CHANGELOG.md. Helm never reports an unread values key, which is why this fails the render rather than letting the install succeed while doing something else." (join "\n  - " $bad)) -}}
{{- end -}}
{{- end -}}

{{/*
agentops.retiredRuntimeVolumeKeysGuard — kept as its own guard because the
message it carries is about the VOLUME concept moving to the Pipeline, which is
a different migration from the values restructure above.

An AgentRuntime declares no volume at all, and an operator who deliberately
pointed one at a claim the chart did not create would otherwise keep every
signal of success while the release-wide claim was used instead — every
conversation on that install answering out of the wrong volume.
*/}}
{{- define "agentops.retiredRuntimeVolumeKeysGuard" -}}
{{- $root := . -}}
{{- $retired := list -}}
{{- range $i, $rt := (.Values.runtimes | default list) -}}
{{- range $k := list "contextPvcRef" "homePvcRef" "workspacePvcRef" -}}
{{- if hasKey $rt $k -}}
{{- $retired = append $retired (printf "runtimes[%d].%s" $i $k) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range $k := list "contextPvcRef" "homePvcRef" "workspacePvcRef" -}}
{{- if hasKey (dig "agentops" "runtimeDefaults" dict ($root.Values.global | default dict)) $k -}}
{{- $retired = append $retired (printf "global.agentops.runtimeDefaults.%s" $k) -}}
{{- end -}}
{{- end -}}
{{- if $retired -}}
{{- fail (printf "These values are GONE, not renamed: %s. An AgentRuntime declares no volume at all — persistence is WIRING, and it moved to the Pipeline. Set it release-wide under persistence.context / persistence.workspace, which reach every conversation with nothing restated; or per route under pipelines[].persistence.context.claimName (or .volumeName) for a route that keeps its state somewhere of its own. A runtime CR still carrying the retired field contributes no volume after this upgrade." (join ", " $retired)) -}}
{{- end -}}
{{- end -}}

{{- define "agentops.retiredPersistenceKeysGuard" -}}
{{- $p := .Values.persistence -}}
{{- $retired := list -}}
{{- range $k := list "enabled" "name" "size" "storageClassName" "accessModes" "volumeName" "existingClaim" -}}
{{- if hasKey $p $k -}}
{{- $retired = append $retired (printf "persistence.%s" $k) -}}
{{- end -}}
{{- end -}}
{{- if $retired -}}
{{- fail (printf "These values moved under persistence.context and are no longer read: %s. Rewrite them there — for example persistence.enabled becomes persistence.context.enabled. If this install already holds an agentops-home claim, set persistence.context.existingClaim: agentops-home as well, which keeps the volume you have and copies nothing." (join ", " $retired)) -}}
{{- end -}}
{{- end -}}

{{- /* THE DOMAIN AGENT SELF-CLOSE INSTRUCTION (coordinator-deployment-mode,
task 3) — appended to every bundle profile's prompt, pipelines mode and
coordinator mode alike, since both reference the SAME AgentProfile object.

Only load-bearing where a THREAD binds the conversation: `/close` is a reply-
path command on a bound channel's thread (invariants.md, "Closing itself is
still /close on a thread"). A coordinator-mode MEMBER conversation binds no
channel of its own, so the instruction is a harmless no-op there — the
instruction says so, rather than claiming a capability that mode does not
grant. Ending a MEMBER conversation is the reaper's and the coordinating
agent's job (coordinator-self-heal), not this agent's own. */ -}}
{{- define "agentops.selfCloseInstruction" -}}
If a thread is bound to this conversation and you judge the problem it is
about to be resolved, you may end it yourself by replying with `/close` as
your message — the same command a person uses to end a conversation. Only do
this once you are confident: closing drops it from any further follow-up on
this incident. If no thread is bound here, this instruction does nothing —
leave ending the conversation to whatever invoked you.
{{- end -}}

{{- /* THE MEMBER SCOPE INSTRUCTION — appended beside self-close, same reach
(every bundle profile, both wiring modes, same object), same THREAD-PRESENCE
branch selfCloseInstruction already uses, for the same reason: a
Pipeline-addressed conversation has its own thread and a human typing into
it, so "a reply confirms it" still holds exactly as each profile's own
describe-and-stop text already says. A coordinator-mode MEMBER has none, so
without the second branch the agent has no way to know a mutating action
still needs somebody's sign-off beyond its own judgment — which is exactly
what let it reload a healthy integration unasked (measured live,
2026-10-03): it read "reload" as narrow and safe, nothing told it that
narrow-and-safe is still not its call to make without a thread.

findReusableMember (internal/chat/coordinate.go) is what makes "wait to be
re-invoked" a real mechanism rather than a dead end: a live, unclosed member
invoked again under the SAME (parent, entry) reattaches to this exact
conversation, so the authorized follow-up arrives as an ordinary next input
with every finding already in context — never a blank restart. */ -}}
{{- define "agentops.memberScopeInstruction" -}}
Your task names exactly what you may do. Asked to investigate or report,
stay read-only — propose a fix, never perform it, even one you are certain
is safe. Only a task that explicitly authorizes a specific change is your
license to make it, and only that change, nothing broader it reminds you of
along the way.

If a thread is bound to this conversation, a reply there confirming it —
"yes", "do it", "go ahead" — is that authorization. Do exactly what you
described, once, and never ask twice.

If no thread is bound, you have nobody to ask directly: describe what you
would do and end your turn there. Whoever invoked you decides what happens
next, and tells you so directly, as your next task, if they authorize it.
Never read a later message as authorization unless it says so plainly.
{{- end -}}

{{- /* Appends the self-close instruction and the member-scope instruction
above to a profile's own prompt text, never discarding any of the three.
Call with `(dict "text" <systemPrompt value>)`. */ -}}
{{- define "agentops.withSelfClose" -}}
{{- $role := trim (.text | default "") -}}
{{- $extra := trim (include "agentops.selfCloseInstruction" .) -}}
{{- $scope := trim (include "agentops.memberScopeInstruction" .) -}}
{{- $pieces := list -}}
{{- with $role }}{{ $pieces = append $pieces . }}{{ end -}}
{{- with $extra }}{{ $pieces = append $pieces . }}{{ end -}}
{{- with $scope }}{{ $pieces = append $pieces . }}{{ end -}}
{{ join "\n\n" $pieces }}
{{- end -}}

{{- /* THE RELEASE-WIDE WIRING POSTURE (coordinator-deployment-mode): "pipelines"
or "coordinator", resolved from `.Values.global` alone so every subchart can
call this exactly as it calls every other helper in this file.

Unset follows demo mode — off, the posture is "pipelines" (today's behaviour,
byte-identical); `global.demo.enabled: true` selects "coordinator" instead, so
a turnkey install exercises the Coordinator model out of the box. Either value
set explicitly wins outright, in both directions: `wiringMode: pipelines`
under demo mode keeps today's single-Pipeline demo.

THIS CONTROLS RENDERING ONLY. No CRD, CEL rule or admission check anywhere
makes a Pipeline and a Coordinator mutually exclusive — see wiring-mode's own
spec and `.claude/rules/wiring.md`. */ -}}
{{- define "agentops.wiringMode" -}}
{{- $g := .Values.global | default dict -}}
{{- $m := dig "agentops" "wiringMode" "" $g -}}
{{- if not $m -}}
{{- if dig "demo" "enabled" false $g -}}
{{- $m = "coordinator" -}}
{{- else -}}
{{- $m = "pipelines" -}}
{{- end -}}
{{- end -}}
{{- if not (has $m (list "pipelines" "coordinator")) -}}
{{- fail (printf "global.agentops.wiringMode: %q is not a recognized value — it accepts exactly \"pipelines\" or \"coordinator\"" $m) -}}
{{- end -}}
{{- $m -}}
{{- end -}}

{{- /* EVERY ENABLED BUNDLE'S COORDINATOR-MODE CONTRIBUTION, gathered through
the SAME bundle registry and context-construction `agentops.defaultRuntimeGuard`
already uses above — re-deriving through each bundle's own
`<bundle>.coordinatorContribution` helper is what keeps this from drifting from
what actually rendered, exactly as that guard's own comment argues.

Each bundle's helper returns the sources its own wiring would have claimed and
the AgentCapability entries its own wiring would have rendered (coordinator
mode's `capabilities.yaml` in that bundle), as YAML this helper decodes with
`fromYaml` and re-aggregates. Returns YAML: `sources: [...]` (deduped bundle
source names) and `agents: [...]` (dicts: name, capability, description) —
decoded by `chart/templates/coordinator.yaml`. */ -}}
{{- define "agentops.coordinatorContributions" -}}
{{- $root := . -}}
{{- $sources := list -}}
{{- $agents := list -}}
{{- range $b := list
      (dict "key" "kubernetes" "helper" "kubernetes.coordinatorContribution" "gated" false)
      (dict "key" "home-assistant" "helper" "home-assistant.coordinatorContribution" "gated" true)
      (dict "key" "prometheus" "helper" "prometheus.coordinatorContribution" "gated" true)
      (dict "key" "pulse" "helper" "pulse.coordinatorContribution" "gated" true) -}}
{{- $bv := index $root.Values $b.key -}}
{{- if and $bv (or (not $b.gated) $bv.enabled) -}}
{{- $ctx := dict "Values" (merge (deepCopy $bv) (dict "global" $root.Values.global)) "Release" $root.Release "Chart" $root.Chart -}}
{{- $contrib := fromYaml (include $b.helper $ctx) -}}
{{- range $s := ($contrib.sources | default list) -}}
{{- if not (has $s $sources) -}}{{- $sources = append $sources $s -}}{{- end -}}
{{- end -}}
{{- range $a := ($contrib.agents | default list) -}}
{{- $agents = append $agents $a -}}
{{- end -}}
{{- end -}}
{{- end -}}
sources:
{{ toYaml $sources | indent 2 }}
agents:
{{ toYaml $agents | indent 2 }}
{{- end -}}

{{- /* WHERE A PLATFORM POD RUNS. The platform pods are everything this release
runs outside the conversations namespace: the manager, NATS, the Telegram
gateway and every MCP server. `global.agentops.platformNodeSelector` places all
of them at once; a component's own `nodeSelector` REPLACES it for that
component, so the one pod that must sit elsewhere says so itself. Empty on both
sides renders nothing, which is what an install that sets neither already gets.

Not for the runtime pods, housekeeping or the context probe: those are
conversation-side workloads, placed by the runtime's own `nodeSelector`.

Call it as
  {{ include "agentops.nodeSelector" (dict "own" $own "global" .Values.global) | nindent 6 }}
inside a pod spec. `.global` is the release's `.Values.global` from any chart. */ -}}
{{- define "agentops.nodeSelector" -}}
{{- $own := .own | default dict -}}
{{- $platform := dig "agentops" "platformNodeSelector" dict (.global | default dict) -}}
{{- $chosen := ternary $own $platform (not (empty $own)) -}}
{{- with $chosen }}
nodeSelector:
{{ toYaml . | indent 2 }}
{{- end }}
{{- end -}}

{{- /* THE CONSOLE FRONTEND'S SELECTOR LABELS, defined ONCE. Its Deployment
(selector and pod template), its Service and its NetworkPolicy all take them
from here, so a policy cannot select labels the pods do not carry — the
failure networkpolicy.yaml documents: a wrong label leaves a pod unrestricted
and looks correct. A test renders all three and proves each selects exactly
the frontend's pods and not the console backend's. */ -}}
{{- define "agentops.consoleFrontendLabels" -}}
app.kubernetes.io/name: agentops-console-frontend
app.kubernetes.io/component: console-frontend
{{- end -}}

{{- /* THE CONSOLE BACKEND'S PORT, read defensively: `--reuse-values` keeps a
previous release's `console:` map without the `backend:` sub-map. */ -}}
{{- define "agentops.consoleBackendPort" -}}
{{- (.Values.console.backend | default dict).port | default 8080 -}}
{{- end -}}

{{- /* THE CONSOLE BACKEND'S IMAGE, read defensively like the port: a
`--reuse-values` upgrade keeps a previous release's `console:` map without
`backend.image`, so each half falls back to the chart's own default (the same repository and
tag as `console.backend.image` in values.yaml — move them together). */ -}}
{{- define "agentops.consoleBackendImage" -}}
{{- $img := ((.Values.console.backend | default dict).image | default dict) -}}
{{- printf "%s:%s" ($img.repository | default "ghcr.io/kostiantyn-matsebora/agentops-console-backend") (toString ($img.tag | default "0.50.0")) -}}
{{- end -}}

{{- /* THE CONSOLE BACKEND'S NAME: its workload, Service and ServiceAccount,
`agentops-console-backend`, spelled once and symmetric with the frontend's
`agentops-console-frontend`. The console is the product's own component, so it
is not `agentops-adapter-<name>`, and it never follows `console.name`: the
frontend's nginx proxies to this fixed name. The manager reaches the same name
by the `app.kubernetes.io/name: agentops-console` label the ChannelAdapter
carries (channels domain, AdapterWorkloadName) — move them together. */ -}}
{{- define "agentops.consoleBackendName" -}}
agentops-console-backend
{{- end -}}

{{- /* THE COMMAND CREDENTIAL, base64, resolved ONCE per render and shared by
its two Secrets: the manager's own (command-auth.yaml) and the console's copy
(a `commandToken` key of the Secret its Channel reads, console.yaml). Helm
cannot hand a generated value from one template file to another, so the first
caller resolves it and records it on a scratch dict of the root context, never on `.Values`; the second reads
the record, whichever file Helm renders first.

SOURCES, IN ORDER: an explicit commandAuth.token, the live Secret, then — only
when the chart owns the Secret AND the render can tell "missing" from
"unknown" (an install, or a renderer connected to a cluster) — generation. A
cluster-less upgrade therefore resolves to the empty string and mints nothing,
the same rule adapter-auth.yaml follows. */ -}}
{{- define "agentops.commandCredentialB64" -}}
{{- $ca := .Values.commandAuth -}}
{{- if not (hasKey . "agentopsScratch") -}}
{{- $_ := set . "agentopsScratch" (dict) -}}
{{- end -}}
{{- $scratch := get . "agentopsScratch" -}}
{{- if hasKey $scratch "commandCredential" -}}
{{- get $scratch "commandCredential" -}}
{{- else -}}
{{- $val := "" -}}
{{- if $ca.token -}}
{{- $val = $ca.token | b64enc -}}
{{- else -}}
{{- $existing := lookup "v1" "Secret" .Release.Namespace ($ca.existingSecret | default $ca.secretName) -}}
{{- if and $existing $existing.data -}}
{{- $val = index $existing.data "token" | default "" -}}
{{- end -}}
{{- if and (not $val) (not $ca.existingSecret) (or .Release.IsInstall (eq (include "agentops.clusterConnected" .) "true")) -}}
{{- $val = randAlphaNum 32 | b64enc -}}
{{- end -}}
{{- end -}}
{{- $_ := set $scratch "commandCredential" $val -}}
{{- $val -}}
{{- end -}}
{{- end -}}
