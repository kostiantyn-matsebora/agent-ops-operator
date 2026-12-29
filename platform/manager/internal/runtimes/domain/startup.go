package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimes/contract"
)

// A runtime pod that never STARTS used to be immortal.
//
// Reaping handled Succeeded and Failed; Pending was counted as active —
// correctly, since a stuck pod must not invent capacity — but nothing bounded
// how long it could sit there. On 2026-08-20 a corrupt filesystem on the shared
// context volume left five pods in ContainerCreating for fifteen hours. They held
// every slot, starved six conversations behind them, and the install reported
// NOTHING: no condition, no event, no log line. The only condition present said
// DeliveryPending=False / AllDelivered, which reads as healthy.
//
// This file is the evidence half of the fix. The reaping half is in the
// reconciler; what makes either useful is that the REASON reaches an operator,
// so a deadline that recorded only "deadline exceeded" would reproduce the
// original failure with a timer attached.

// DefaultRuntimeStartDeadline bounds how long a runtime pod may sit without
// reaching Running.
//
// Generous on purpose: it must clear a cold image pull of a multi-gigabyte
// runtime image on a slow link, because reaping a pod that was merely still
// pulling would turn a slow start into a restart loop that never finishes one.
// The failures it is aimed at do not resolve in ten minutes or in ten hours.
const DefaultRuntimeStartDeadline = contract.DefaultStartDeadline

// runtimeStartBackoffBase and runtimeStartBackoffMax bound the delay between
// attempts after a pod fails to start. Doubling from the base, capped — an
// environmental failure must not be retried at reconcile speed, and must not
// back off so far that recovery goes unnoticed for an hour.
const (
	runtimeStartBackoffBase = 30 * time.Second
	runtimeStartBackoffMax  = 10 * time.Minute
)

// Reasons for the RuntimeStarted condition. They are also the classification:
// only ReasonVolumeUnavailable is attributable to context storage, and only
// that one may be offered to the storage breaker.
const (
	// ReasonVolumeUnavailable: the pod's volumes never became usable. This is
	// the storage-attributable case.
	ReasonVolumeUnavailable = contract.ReasonVolumeUnavailable
	// ReasonUnschedulable: no node would take the pod.
	ReasonUnschedulable = contract.ReasonUnschedulable
	// ReasonImageUnavailable: the image could not be pulled.
	ReasonImageUnavailable = contract.ReasonImageUnavailable
	// ReasonNotStarted: past the deadline for a reason the pod does not
	// classify. Named rather than guessed — a wrong attribution is worse than
	// an honest "did not start", because it sends the reader somewhere else.
	//
	// Deliberately absent from the contract package: it is the one reason a
	// caller outside this module must never act on (activity-telemetry design
	// D2 — it means "still booting as expected", not an anomaly).
	ReasonNotStarted = "NotStarted"
	// ReasonInitContainerFailed: an init container — the workspace-sync
	// clone (multi-repo-workspace design D9) or egress-init — exited non-zero
	// before the agent ever ran. Distinct from ReasonNotStarted because the
	// container's own termination message IS the cause, not an inference
	// from pod-level conditions.
	ReasonInitContainerFailed = contract.ReasonInitContainerFailed
	// ReasonStarted: the pod reached Running.
	ReasonStarted = contract.ReasonStarted
)

// The stable container names of the built pod, checked here to tell "the agent
// never got to run" apart from "the agent ran and then exited", and to name the
// mediation containers when they are the ones stuck. The pod builder names its
// containers with these same constants.
const (
	WorkerContainerName  = "worker"
	EgressProxyContainer = "egress-proxy"
	EgressInitContainer  = "egress-init"
)

// StartOverdue reports whether a pod created at `created` is past its start
// deadline. A pod that HAS started is never overdue: the caller asks only of one
// that has not.
//
// Measured from the pod's CREATION, not from status.startTime: startTime is set
// when the kubelet accepts the pod, and a pod that no kubelet ever accepted —
// the unschedulable case — would otherwise never become overdue at all.
func StartOverdue(created time.Time, deadline time.Duration, now time.Time) bool {
	return now.Sub(created) > deadline
}

// StartBackoff is how long to wait after `failures` consecutive failed starts.
// Derived from the count, never stored, so there is one source of truth for when
// the next attempt is due.
func StartBackoff(failures int32) time.Duration {
	if failures <= 0 {
		return 0
	}
	d := runtimeStartBackoffBase
	for i := int32(1); i < failures; i++ {
		d *= 2
		if d >= runtimeStartBackoffMax {
			return runtimeStartBackoffMax
		}
	}
	return d
}

// Evidence is what one failing pod condition said, quoted rather than
// paraphrased.
type Evidence struct {
	Reason  string
	Message string
}

// Waiting and Terminated are the two container states the classification reads.
type (
	Waiting struct {
		Reason  string
		Message string
	}
	Terminated struct {
		ExitCode int32
		Reason   string
		Message  string
	}
)

// ContainerFacts is one container's state, reduced to what the classification
// reads. At most one of Waiting and Terminated is set.
type ContainerFacts struct {
	Name       string
	Waiting    *Waiting
	Terminated *Terminated
}

// StartFacts is what a stuck pod says about itself, as plain data. A handler
// reads the pod and fills it: NotScheduled and NotReadyToStart are set only
// when that condition is present AND False.
type StartFacts struct {
	// NotScheduled is PodScheduled=False: no node took the pod.
	NotScheduled *Evidence
	// NotReadyToStart is PodReadyToStartContainers=False: the sandbox and its
	// VOLUMES are not ready.
	NotReadyToStart *Evidence
	InitContainers  []ContainerFacts
	Containers      []ContainerFacts
}

// StartFailure is what a stuck pod says about itself.
type StartFailure struct {
	// Reason is the condition reason, one of the Reason* constants.
	Reason string
	// Message is the pod's OWN evidence, quoted rather than paraphrased. The
	// manager does not diagnose storage; it reports what the kubelet said.
	Message string
	// Storage reports whether this failure is attributable to context storage,
	// and therefore whether it may count toward treating storage as an outage.
	// A pod that cannot be scheduled or cannot pull an image is a different
	// fault, and letting it open a STORAGE breaker would hold every
	// conversation for a reason that has nothing to do with storage.
	Storage bool
}

// ClassifyStuckPod reads a pod's own facts for why it has not started.
//
// Deliberately NOT event-driven. The manager holds `create` and `patch` on
// events and no read verbs at all, and granting it namespace-wide event reads
// to improve one message would be a real privilege expansion for a cosmetic
// gain. Everything needed is on the pod, which the reconciler already watches:
//
//   - PodScheduled=False means no node took it.
//   - PodReadyToStartContainers=False means the sandbox and its VOLUMES are not
//     ready. This is the discriminator the outage turned on — it stays False
//     exactly while a volume will not attach, and it flips True before image
//     pulling begins, so a slow pull can never be mistaken for a bad volume.
//   - A waiting container reason names an image problem when there is one.
func ClassifyStuckPod(f StartFacts) StartFailure {
	if c := f.NotScheduled; c != nil {
		return StartFailure{
			Reason:  ReasonUnschedulable,
			Message: condEvidence("pod is not scheduled", c),
			Storage: false,
		}
	}
	if reason, msg, ok := imageProblem(f); ok {
		return StartFailure{
			Reason:  ReasonImageUnavailable,
			Message: strings.TrimSpace(fmt.Sprintf("container image unavailable (%s): %s", reason, msg)),
			Storage: false,
		}
	}
	if name, msg, ok := InitContainerFailure(f); ok {
		return StartFailure{
			Reason:  ReasonInitContainerFailed,
			Message: fmt.Sprintf("init container %q failed: %s", name, msg),
			Storage: false,
		}
	}
	if c := f.NotReadyToStart; c != nil {
		return StartFailure{
			Reason: ReasonVolumeUnavailable,
			Message: condEvidence(
				"pod is not ready to start containers, which is what an unattached or unmountable volume looks like",
				c) + waitingSuffix(f) + MediationSuffix(f),
			Storage: true,
		}
	}
	return StartFailure{
		Reason: ReasonNotStarted,
		Message: "runtime pod did not reach Running before its start deadline" +
			waitingSuffix(f) + MediationSuffix(f),
		Storage: false,
	}
}

// condEvidence renders a condition as prose plus whatever the kubelet actually
// wrote, so the reader gets the raw string and not only our reading of it.
func condEvidence(lead string, c *Evidence) string {
	var b strings.Builder
	b.WriteString(lead)
	if c.Reason != "" {
		fmt.Fprintf(&b, " [%s]", c.Reason)
	}
	if m := strings.TrimSpace(c.Message); m != "" {
		fmt.Fprintf(&b, ": %s", m)
	}
	return b.String()
}

// isImagePullReason reports the waiting reasons that mean the image, not the volume.
//
// CreateContainerConfigError is deliberately absent: it means a referenced
// ConfigMap or Secret is missing, not that the image is. Filing it here would
// send the reader to a registry over a wiring problem, and the honest NotStarted
// fallback names it without guessing.
func isImagePullReason(reason string) bool {
	switch reason {
	case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ImageInspectError", "RegistryUnavailable":
		return true
	}
	return false
}

// allContainers is the init containers followed by the regular ones, which is
// the order the waiting scans read them in.
func allContainers(f StartFacts) []ContainerFacts {
	return append(append([]ContainerFacts{}, f.InitContainers...), f.Containers...)
}

// MediationSuffix names the mediation containers when they are the ones stuck.
//
// The classifier already scans init container statuses, so a proxy that cannot
// pull or will not start already fails the pod with the kubelet's own reason.
// What it could not say is WHICH container, and that matters here more than
// usual: "init container waiting" sends an operator to the runtime image, while
// the actual answer is that the enforcing proxy is the thing that did not come
// up — and until it does, the pod fails closed by design rather than by fault.
func MediationSuffix(f StartFacts) string {
	var stuck []string
	for _, cs := range f.InitContainers {
		if cs.Name != EgressProxyContainer && cs.Name != EgressInitContainer {
			continue
		}
		if cs.Waiting != nil || (cs.Terminated != nil && cs.Terminated.ExitCode != 0) {
			stuck = append(stuck, cs.Name)
		}
	}
	if len(stuck) == 0 {
		return ""
	}
	sort.Strings(stuck)
	return " (egress mediation: " + strings.Join(stuck, ", ") +
		" has not started, so the agent reaches nothing until it does)"
}

// InitContainerFailure reports a terminated-with-error init container — the
// shape a workspace-sync clone failure or an egress-init failure takes
// (design D9: the init container "exits non-zero with a message naming the
// repository and the cause"). Checked ahead of PodReadyToStartContainers
// because a terminated container's own message is more specific than
// anything inferred from a pod-level condition, and because this is the
// only check here that reads Terminated rather than Waiting: imageProblem
// and the waiting-reason suffixes below are both about a container still
// trying, not one that already gave up.
func InitContainerFailure(f StartFacts) (name, message string, ok bool) {
	for _, cs := range f.InitContainers {
		t := cs.Terminated
		if t == nil || t.ExitCode == 0 {
			continue
		}
		msg := strings.TrimSpace(t.Message)
		if msg == "" {
			msg = strings.TrimSpace(t.Reason)
		}
		return cs.Name, msg, true
	}
	return "", "", false
}

// imageProblem reports an image-related waiting reason on any container.
func imageProblem(f StartFacts) (reason, message string, ok bool) {
	for _, cs := range allContainers(f) {
		w := cs.Waiting
		if w != nil && isImagePullReason(w.Reason) {
			return w.Reason, strings.TrimSpace(w.Message), true
		}
	}
	return "", "", false
}

// waitingSuffix appends the containers' own waiting reasons, deduplicated and
// ordered, so the message carries the kubelet's vocabulary rather than ours.
func waitingSuffix(f StartFacts) string {
	seen := map[string]bool{}
	for _, cs := range allContainers(f) {
		if w := cs.Waiting; w != nil && w.Reason != "" {
			seen[w.Reason] = true
		}
	}
	if len(seen) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(seen))
	for r := range seen {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons) // stable: a message that reshuffles reads as a change
	return " (containers waiting: " + strings.Join(reasons, ", ") + ")"
}
