---
title: The console
permalink: /console/
description: >-
  A browser view of the whole install that is also a channel and a signal
  source. What each view answers, and how to decide who may reach it.

next:
  eyebrow: Next
  title: Decide whether to trust it
  body: >-
    An agent runs model output in your cluster. What a default install grants,
    what each of the three walls bounds, and what is still open.
  url: /agent-ops-operator/security/
---

The console is where you watch agents work, and where you talk to them.

It ships **enabled by default**. `console.enabled: false` removes every console
object in one value.

## What it is

Three things at once, and the third is the one people miss.

- **A viewer.** Every agentops object in the namespace, every conversation, and
  the live traffic between components.
- **A channel.** An agent's answer arrives in a thread on the screen you are
  already watching, and you can reply there.
- **A signal source.** *New conversation* starts work, so you never need a chat
  surface to ask an agent something.

It reads Kubernetes and it reads the manager. It is **not a second source of
truth** — every view is the cluster, rendered.

## Two workloads, one entry

The console runs as two workloads.

| Workload | Does | Holds |
|---|---|---|
| Backend | The channel and signal adapter, and the browser's API | Every credential the console has |
| Frontend | Serves the app and proxies `/api` to the backend | **No credential** |

**The Service `agentops-console` is the one entry.** It is the frontend's, so
the Ingress and your port-forward target it.

The backend admits the frontend alone. Anything of your own that pointed at the
old adapter Service must point at `agentops-console` instead.

## The tour

Five views, one question each. Each is an optional module, covered below.

There is **one look**, the workspace. The earlier `classic` look is removed.
An install that still names it gets a warning at render time and the default.

Every field and control is in
[the console reference](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/console.md).

{: .ao-tabs #console}
- **Overview** — Is anything wrong right now?

  The manager, capacity, the workloads and every condition that is not `True`, on one page.

  ![Manager version and leader, two of five runtime slots in use, the runtime images, live-activity telemetry, tables of workloads and adapters, and one problem: a signal source no pipeline claims.]({{ '/assets/img/console/overview-light.png' | relative_url }})

- **Topology** — What is moving between components?

  The install as a live graph: what you declared, what runs, and every hop between them, replayable.

  ![The Model view: sources, adapters, three pipelines, profiles, runtimes, toolsets and channels, boxed by the bundle that installs them, with a live hop feed beside the graph listing model and tool calls.]({{ '/assets/img/console/topology-light.png' | relative_url }})

- **Conversations** — What has the fleet been asked, and what did one agent actually do?

  An inbox, the list and the open thread side by side, where you can also
  reply or start a new one. While an agent works, its live trace streams
  inline — thinking, tool calls, the reply as it is written.

  ![The Conversations view with nothing open: the inbox rail with its Open, Working, Mine, Errored, Pipelines & Coordinators and Closed scopes, their counts, and a coordination tree — a two-level incident collapsed under its root, a pending alert and a working chat conversation.]({{ '/assets/img/console/conversations-light.png' | relative_url }})

  ![An open thread mid-run: a thinking block, a reply line and a finished tool call streamed in live, above a conversation that is still Working with no reply yet.]({{ '/assets/img/console/conversation-trace-light.png' | relative_url }})

- **Queues** — What is waiting, and what is stuck?

  The work queue and the delivery queue, each stalled row naming its cause.

  ![The work queue with three conversations, one flagged at runtime ceiling, the delivery queue per adapter with the oldest operation in each, and a suppressed-signal cooldown.]({{ '/assets/img/console/queues-light.png' | relative_url }})

- **Configuration** — What is wired to what?

  Every kind in a table, a Pipeline's whole route on one line.

  ![Three pipelines, each showing its profile, the sources it claims, the channels it posts to, its toolsets, tools mode, MCP configs and Ready status.]({{ '/assets/img/console/configuration-light.png' | relative_url }})

## Themes

A theme is a named set of colour tokens. Every module draws from
tokens alone, so a theme restyles all five views at once.

| Who chooses | How |
|---|---|
| The install | `console.defaultTheme`, for a viewer who has chosen none |
| A viewer | Their own choice, which wins and is remembered |

**One theme ships today, `default`.** The header's theme switcher appears
only once a second theme is registered, so no viewer has a choice to make yet.

A theme id the console does not ship fails the render, so a typo never reaches
a browser.

## Modules

Each view is a module, and each is optional.

| Module | View |
|---|---|
| `overview` | Overview |
| `queues` | Queues |
| `config` | Configuration |
| `topology` | Topology |
| `conversations` | Conversations |

Turn one off with `console.modules.<id>.enabled: false`.

- A disabled module is never composed, so its backend routes do not exist.
- Its view leaves the navigation, because the frontend loads only the modules
  the backend lists.
- An id not in the table fails the render and names the ones that are.

## Authentication

The console can instruct an agent. In an install where that agent may act on the
cluster, this is a control plane rather than a viewer, so decide this before you
expose it.

{: .ao-callout}
> **An unconfigured token authorizes nobody.** "No token set" never means "no
> authentication required". A console with no token answers a wrong password and
> an absent one identically.

### The shipped mode: a shared token

The chart generates a token on install and stores it in a Secret.

| What | Where |
|---|---|
| Secret | `agentops-console-<console.name>`, default `agentops-console-console` |
| Key | `uiToken` |
| Pin or rotate it | `console.auth.uiToken` |
| Supply your own Secret | `console.auth.existingSecret` |

Read the generated one:

```sh
kubectl -n agent-ops get secret agentops-console-console \
  -o jsonpath='{.data.uiToken}' | base64 -d
```

```powershell
kubectl -n agent-ops get secret agentops-console-console `
  -o jsonpath='{.data.uiToken}' | base64 -d
```

**A redeploy does not sign anyone out.** The Secret is generated on install
only, and it is kept rather than regenerated. Rotating the token is something
you ask for with `console.auth.uiToken`, never something an upgrade does to you.

A signed-in browser holds a session cookie for 12 hours.

### Declaring your own authenticator

Put oauth2-proxy, Cloudflare Access or an ext-authz filter in front, and tell
the release that you did. **Two values, and both are required.**

```yaml
console:
  auth:
    enabled: false
    externalAuthenticator: oauth2-proxy
```

The render **fails** if `enabled` is false and nothing is named. Half of it is
not a configuration — it is the failure mode where a fresh install is wide open,
and it is refused rather than warned about.

The name is recorded, not verified. The chart cannot see what sits in front of
the Service, so it makes the release answer *what protects this console?*

### What the proxy must do

The console trusts these headers, in this order. It takes the first one with a
value and stops.

| Order | Header |
|---|---|
| 1 | `X-Forwarded-Preferred-Username` |
| 2 | `X-Forwarded-Email` |
| 3 | `X-Forwarded-User` |
| 4 | `X-Auth-Request-Preferred-Username` |
| 5 | `X-Auth-Request-Email` |
| 6 | `X-Auth-Request-User` |

Three requirements follow, and none of them is optional.

1. **Be the only route to the Service.** A port-forward, or a pod in the same
   namespace, bypasses the proxy entirely.
2. **Strip all six from the client.** A header the proxy does not strip is a
   header a browser can set, and the console has no way to tell the two apart.
3. **Forward one of them.** Whichever your identity provider gives you.

Forwarding no identity is allowed, and its consequence is stated rather than
hidden.

| The request carries | The console does |
|---|---|
| An identity header | Serves reads, allows writes, logs every write against that identity |
| No identity header | Serves reads, **refuses writes**, and invents no name |

The console says so on screen. The masthead reads `unknown` instead of a name,
which is the only visible sign that the proxy in front is forwarding nothing.

Writes can also be turned off outright, for everyone, with
`console.write.enabled: false`. The affordances disappear and the endpoints
refuse, so it is a boundary rather than a preference.

For the ingress annotations, the read-only Role and the full values list, see
[the console reference](https://github.com/kostiantyn-matsebora/agent-ops-operator/blob/master/docs/console.md).

## What it cannot do

**No write path to the Kubernetes API exists in the console module.** Not
disabled, not gated — absent. Its Role carries no write verb on any agentops
kind, so it cannot edit a Pipeline, a profile or a toolset even if something
asked it to.

**It also holds no RBAC on Conversations or Signals at all.** Both are read
from the manager, not watched over the Kubernetes API — see
[the state read surface](contracts.md#the-state-read-surface).

The only writes anywhere go to the manager, never to Kubernetes.

A message is a signal, posted the same way any other signal adapter would.
Closing, reopening, deleting and marking read go over a separate command
surface, with its own credential.

Everything else you see is a read.

Wiring is declared in YAML and belongs to whatever manages your cluster. A
console that edited it would be competing with your GitOps.
