package integration

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/configschema"
)

// Chart-render assertions for the console bundle.
//
// The properties worth pinning are the ones a template edit can quietly break:
// that disabling it renders NOTHING, that the chart ships no workload objects
// (the reconciler owns them), and that the RBAC it does ship is read-only and
// scoped to agentops.dev. Skipped when helm is not installed — CI has it.

// The pi runtime is ON by default and the chart's default runtime. Almost every
// test here pins one other thing -- another bundle, the egress proxy, the
// runtime guards -- and was written against the reference `claude` bundle alone,
// so helmTemplate renders with pi OFF unless a test says otherwise (a later
// `--set pi.enabled=true` wins). A test about the real out-of-the-box render
// asks for it by name: helmTemplateDefaults.
var baselineArgs = []string{"--set", "pi.enabled=false"}

func helmTemplate(t *testing.T, args ...string) string {
	t.Helper()
	return helmTemplateDefaults(t, append(append([]string{}, baselineArgs...), args...)...)
}

// helmTemplateDefaults renders with the chart's own defaults and nothing added.
func helmTemplateDefaults(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not installed")
	}
	cmd := exec.Command("helm", append([]string{"template", "test", chartDir()}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helm template failed: %v\n%s", err, out)
	}
	return string(out)
}

// helmTemplateErr renders expecting FAILURE and returns the message. Used for
// the guards whose whole value is that they fire. Same baseline as helmTemplate.
func helmTemplateErr(t *testing.T, args ...string) string {
	t.Helper()
	return helmTemplateDefaultsErr(t, append(append([]string{}, baselineArgs...), args...)...)
}

// helmTemplateDefaultsErr is helmTemplateErr against the chart's own defaults.
func helmTemplateDefaultsErr(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not installed")
	}
	cmd := exec.Command("helm", append([]string{"template", "test", chartDir()}, args...)...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("helm template unexpectedly succeeded:\n%s", out)
	}
	return string(out)
}

// The console is ON by default since chart 5.0.0, so the opt-out is what needs
// pinning: ONE value must remove every console object, or the "nothing about
// your install changes" promise in docs/CHANGELOG.md is not true.
func TestConsoleRendersNothingWhenDisabled(t *testing.T) {
	out := helmTemplate(t, "--set", "console.enabled=false")
	// console-specific names only: "kind: ChannelAdapter" appears in the CRD
	// definition itself, which ships regardless
	for _, needle := range []string{"agentops-console", "app.kubernetes.io/name: agentops-console"} {
		if strings.Contains(out, needle) {
			t.Fatalf("console.enabled=false must render nothing, found %q", needle)
		}
	}
}

// ...and that the default really is on, since that is the breaking half of the
// major bump.
func TestConsoleIsEnabledByDefault(t *testing.T) {
	out := helmTemplate(t)
	if !strings.Contains(out, "app.kubernetes.io/name: agentops-console") {
		t.Fatal("console.enabled must default to true (chart 5.0.0)")
	}
}

func TestConsoleBundleIsCRsAndRBACOnly(t *testing.T) {
	out := helmTemplate(t, "--set", "console.enabled=true")

	for _, needle := range []string{
		"kind: ChannelAdapter",
		"serviceAccountName: agentops-console-backend",
		"singleton: true",
		"port: 8080",
		// A VIEWER, not a transport: it renders only what it is sent, so the
		// manager must deliver it its own users' messages. Without this the
		// console shows an answer with no question above it, which is the bug
		// the per-destination delivery rule was written for.
		"echoesOwnMessages: false",
		"kind: Channel",
		"adapter: console",
		"credentialsSecretRef",
		"uiToken",
		// the origination half: an externally-served SignalAdapter plus the
		// source it originates from
		"kind: SignalAdapter",
		"servedBy:",
		"kind: SignalSource",
	} {
		if !strings.Contains(out, needle) {
			t.Fatalf("console bundle missing %q", needle)
		}
	}

	// the reconciler owns the workload and the Service — a chart-shipped one
	// would make the console deployable only by this chart
	for _, doc := range splitDocs(out) {
		// the FRONTEND is the chart's own workload and only NAMES the backend
		// Service in its env; it is asserted by the frontend tests below
		if !strings.Contains(doc, "agentops-console-backend") || strings.Contains(doc, "agentops-console-frontend") {
			continue
		}
		for _, forbidden := range []string{"kind: Deployment", "kind: Service\n"} {
			if strings.Contains(doc, forbidden) {
				t.Fatalf("chart must not ship %s for the console backend:\n%s", forbidden, doc)
			}
		}
	}
}

// TWO adapter identities, and the SignalAdapter must own NO workload — that is
// the whole point of servedBy, and a chart that gave it an image would quietly
// produce the second pod this design exists to prevent.
func TestConsoleSignalAdapterIsExternallyServed(t *testing.T) {
	out := helmTemplate(t, "--set", "console.enabled=true")
	var sa string
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: SignalAdapter") && strings.Contains(doc, "name: console") {
			sa = doc
		}
	}
	if sa == "" {
		t.Fatal("console SignalAdapter not rendered")
	}
	rules := stripComments(sa)
	if strings.Contains(rules, "image:") {
		t.Fatalf("an externally-served SignalAdapter must declare no image:\n%s", rules)
	}
	if !strings.Contains(rules, "kind: ChannelAdapter") || !strings.Contains(rules, "name: console") {
		t.Fatalf("servedBy must name the serving ChannelAdapter:\n%s", rules)
	}
}

// The console's RBAC is read-only. It gained pods and deployments deliberately
// (install facts exist in no CR), so the check is on VERBS and on the group set
// being exactly the three it needs — not on the absence of pods.
func TestConsoleRoleIsReadOnly(t *testing.T) {
	out := helmTemplate(t, "--set", "console.enabled=true")
	// assert on the RULES, not the prose above them: the template's own comment
	// says the words this check forbids
	rules := findDocByKindAndName(t, out, "Role", "agentops-console-backend")
	assertOnlyReadVerbs(t, rules, "console Role")
	assertRuleGrantsNone(t, rules, "console Role", "create", "update", "patch", "delete", "secrets")
	assertExactlyAPIGroups(t, rules, "console Role",
		`apiGroups: ["agentops.dev"]`, `apiGroups: ["apps"]`, `apiGroups: [""]`, `apiGroups: ["batch"]`)
	// state-store-generic-contract design D-8: the console reads conversations
	// and signals through the manager's /state/* surface now, never the
	// Kubernetes API, so this Role must name neither. This list is
	// platform/console's Kinds var, copied by hand — a Go module may not
	// import another's internal/ (structure.md), so there is no way to share
	// it, and the two must be kept in step on review instead.
	for _, forbidden := range []string{"conversations", "signals"} {
		if strings.Contains(rules, "- "+forbidden+"\n") {
			t.Errorf("console Role must not grant %q, read through /state/* instead:\n%s", forbidden, rules)
		}
	}
	for _, want := range []string{
		"agentcapabilities", "agentprofiles", "agentruntimes", "channels",
		"channeladapters", "coordinators", "mcpconfigs", "mcptoolsets",
		"pipelines", "signaladapters", "signalsources",
	} {
		if !strings.Contains(rules, "- "+want+"\n") {
			t.Errorf("console Role is missing %q, platform/console's Kinds names it:\n%s", want, rules)
		}
	}
}

// assertOnlyReadVerbs fails unless every verbs: line in rules is exactly
// get/list/watch — the console has no write path to the Kubernetes API at
// all, so any other verb would grant something no code in that module uses.
func assertOnlyReadVerbs(t *testing.T, rules, label string) {
	t.Helper()
	for _, line := range strings.Split(rules, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "verbs:") && !strings.HasPrefix(trimmed, "- verbs:") {
			continue
		}
		if !strings.Contains(trimmed, `["get", "list", "watch"]`) {
			t.Fatalf("%s verbs changed:\n%s", label, rules)
		}
	}
}

// assertRuleGrantsNone fails if rules mentions any of forbidden.
func assertRuleGrantsNone(t *testing.T, rules, label string, forbidden ...string) {
	t.Helper()
	for _, f := range forbidden {
		if strings.Contains(rules, f) {
			t.Fatalf("%s must not grant %q:\n%s", label, f, rules)
		}
	}
}

// assertExactlyAPIGroups fails unless rules names exactly len(want) apiGroups
// entries, all of them in want.
func assertExactlyAPIGroups(t *testing.T, rules, label string, want ...string) {
	t.Helper()
	if n := strings.Count(rules, "apiGroups:"); n != len(want) {
		t.Fatalf("%s should cover exactly %d API groups, found %d:\n%s", label, len(want), n, rules)
	}
	for _, w := range want {
		if !strings.Contains(rules, w) {
			t.Fatalf("%s missing %s:\n%s", label, w, rules)
		}
	}
}

// ---- console authentication --------------------------------------------------

// The default authenticates: a token is required, and the config says so. This
// is the half of the switch that must survive every edit to the other half.
func TestConsoleAuthenticatesByDefault(t *testing.T) {
	out := helmTemplate(t)
	// the Channel document specifically: `externalAuthenticator` also names a
	// property in the ChannelAdapter's configSchema, which is documentation
	ch := consoleChannel(t, out)
	if !strings.Contains(ch, "authEnabled: true") {
		t.Fatalf("the console Channel must declare authEnabled: true by default:\n%s", ch)
	}
	if strings.Contains(ch, "externalAuthenticator:") {
		t.Fatalf("no authenticator is named by default — the console is its own:\n%s", ch)
	}
	if !strings.Contains(out, "uiToken:") {
		t.Fatal("the default install must still render the browser token")
	}
}

// consoleChannel returns the rendered console Channel document.
func consoleChannel(t *testing.T, out string) string {
	t.Helper()
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Channel\nmetadata:") && strings.Contains(doc, "adapter: console") {
			return stripComments(doc)
		}
	}
	t.Fatal("no console Channel rendered")
	return ""
}

// Disabling the only gate takes TWO deliberate statements. One alone is a
// configuration that cannot be right, and the chart refuses it rather than
// installing an open console.
func TestConsoleAuthDisabledRequiresAnAuthenticator(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "console.auth.enabled=false")
	for _, want := range []string{"console.auth.externalAuthenticator", "oauth2-proxy"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the guard must name the value to set and an example, got:\n%s", msg)
		}
	}

	out := helmTemplate(t, "--set", "console.auth.enabled=false",
		"--set", "console.auth.externalAuthenticator=oauth2-proxy")
	ch := consoleChannel(t, out)
	if !strings.Contains(ch, "authEnabled: false") ||
		!strings.Contains(ch, `externalAuthenticator: "oauth2-proxy"`) {
		t.Fatalf("both settings must reach the pod through the Channel config:\n%s", ch)
	}
	// The Channel declares credentialsSecretRef and the reconciler projects it
	// with envFrom, so tidying the Secret away would turn "disable auth" into
	// "the console will not start" — with no obvious cause.
	if !strings.Contains(out, "uiToken:") {
		t.Fatal("the token Secret must survive the switch, or the adapter pod cannot start")
	}
}

// ---- console default look ---------------------------------------------------

// console.defaultLook travels as console.write.enabled does: a key of the
// console Channel's config, defaulting to workspace, with a matching enum on the
// ChannelAdapter's configSchema (console-visual-refresh D11).
func TestConsoleDefaultLookReachesTheChannelConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"the default renders workspace", nil, `defaultLook: "workspace"`},
		{"classic renders", []string{"--set", "console.defaultLook=classic"}, `defaultLook: "classic"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ch := consoleChannel(t, helmTemplate(t, tc.args...)); !strings.Contains(ch, tc.want) {
				t.Fatalf("the console Channel config must carry %s:\n%s", tc.want, ch)
			}
		})
	}
}

// The chart fails where the browser falls back: an operator writing the value
// learns of a typo at once, and the message names what would have worked.
func TestConsoleDefaultLookRejectsAnUnknownLook(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "console.defaultLook=sparkly")
	for _, want := range []string{"console.defaultLook", "workspace", "classic", "sparkly"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the guard must name %q, got:\n%s", want, msg)
		}
	}
}

// The ChannelAdapter's configSchema declares the same two looks, so a
// hand-edited Channel naming another one reports on ConfigValid.
func TestConsoleConfigSchemaDeclaresTheDefaultLooks(t *testing.T) {
	s := compiledAdapterSchema(t, helmTemplate(t), "ChannelAdapter", "console")
	for _, look := range []string{"workspace", "classic"} {
		if vs := configschema.Validate(s, []byte(`{"defaultLook":"`+look+`"}`)); len(vs) != 0 {
			t.Fatalf("defaultLook %q must validate clean, got: %v", look, vs)
		}
	}
	if vs := configschema.Validate(s, []byte(`{"defaultLook":"sparkly"}`)); len(vs) == 0 {
		t.Fatal("an unknown defaultLook must be a configSchema violation")
	}
}

// Console Ingress. Exposing the console is when its bearer token starts
// crossing a network, so both the positive shapes and the two guards that
// REFUSE a configuration are pinned here — a guard nobody tests is a guard that
// silently stops firing.

const (
	ingressOn   = "--set=console.ingress.enabled=true"
	ingressHost = "--set=console.ingress.host=console.example.com"
)

// consoleIngress returns the rendered Ingress document, failing if there is not
// exactly one.
func consoleIngress(t *testing.T, out string) string {
	t.Helper()
	var found []string
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Ingress") {
			found = append(found, doc)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected exactly 1 Ingress, found %d:\n%s", len(found), out)
	}
	return found[0]
}

// No Ingress unless asked for: reaching the console means a port-forward or a
// deliberate decision.
func TestConsoleIngressIsOptIn(t *testing.T) {
	if strings.Contains(helmTemplate(t), "kind: Ingress") {
		t.Fatal("default install must render no Ingress")
	}
	// ingress values set while the console itself is off must still render
	// nothing — one value removes every console object, the Ingress included
	out := helmTemplate(t, "--set=console.enabled=false", ingressOn, ingressHost)
	if strings.Contains(out, "kind: Ingress") {
		t.Fatal("console.enabled=false must render no Ingress even with ingress values set")
	}
}

// The Ingress points at the FRONTEND Service and never at the backend's
// (console-ingress): only the frontend reaches the backend, and it proxies /api
// and the live stream itself, so the Ingress needs one rule per host.
func TestConsoleIngressTargetsTheFrontendService(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost))
	for _, want := range []string{"name: agentops-console\n", "number: 8080"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("Ingress backend missing %q:\n%s", want, doc)
		}
	}
	if strings.Contains(doc, "agentops-adapter-") {
		t.Fatalf("the Ingress must name no adapter Service:\n%s", doc)
	}
	// the frontend port follows console.port, never console.backend.port
	moved := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost, "--set=console.port=9443", "--set=console.backend.port=9444"))
	if !strings.Contains(moved, "number: 9443") || strings.Contains(moved, "9444") {
		t.Fatalf("the Ingress must target console.port:\n%s", moved)
	}
}

// extraHosts serve the same console: one rule each, all to the same backend.
func TestConsoleIngressExtraHosts(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost,
		"--set=console.ingress.extraHosts={alt.example.com,legacy.example.com}"))
	for _, want := range []string{"console.example.com", "alt.example.com", "legacy.example.com"} {
		if !strings.Contains(doc, "host: \""+want+"\"") {
			t.Fatalf("missing rule for %s:\n%s", want, doc)
		}
	}
	n := 0
	for _, l := range strings.Split(stripComments(doc), "\n") {
		if strings.TrimSpace(l) == "name: agentops-console" {
			n++
		}
	}
	// the Ingress's own metadata.name plus one backend per host
	if n != 1+3 {
		t.Fatalf("expected 3 rules to the same backend, found %d:\n%s", n, doc)
	}
}

// TLS hosts are DERIVED from host+extraHosts, so a rule host and a certificate
// host cannot drift apart.
func TestConsoleIngressTLSDerivesItsHosts(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost,
		"--set=console.ingress.extraHosts={alt.example.com}",
		"--set=console.ingress.tls.secretName=my-cert"))
	if !strings.Contains(doc, "secretName: my-cert") {
		t.Fatalf("TLS entry missing the named secret:\n%s", doc)
	}
	tls := doc[strings.Index(doc, "tls:"):strings.Index(doc, "rules:")]
	for _, want := range []string{"console.example.com", "alt.example.com"} {
		if !strings.Contains(tls, want) {
			t.Fatalf("derived tls hosts missing %s:\n%s", want, tls)
		}
	}
}

// cert-manager in one value: the annotation plus a derived Secret name.
func TestConsoleIngressClusterIssuer(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost,
		"--set=console.ingress.tls.clusterIssuer=letsencrypt"))
	if !strings.Contains(doc, "cert-manager.io/cluster-issuer: letsencrypt") {
		t.Fatalf("missing issuer annotation:\n%s", doc)
	}
	if !strings.Contains(doc, "secretName: agentops-console-console-tls") {
		t.Fatalf("clusterIssuer must derive a secretName:\n%s", doc)
	}
}

// The raw escape hatch wins over the derived form — it exists for the cases
// derivation cannot express, so derivation must not fight it.
func TestConsoleIngressExistingTLSWins(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost,
		"--set=console.ingress.tls.secretName=derived",
		`--set-json=console.ingress.tls.existing=[{"secretName":"raw","hosts":["only.example.com"]}]`))
	if !strings.Contains(doc, "secretName: raw") || strings.Contains(doc, "secretName: derived") {
		t.Fatalf("tls.existing must render verbatim and suppress derivation:\n%s", doc)
	}
}

// The pre-6.x LIST form still renders. `helm upgrade --reuse-values` carries a
// previous release's console: map forward wholesale, so dropping this branch
// would fail the upgrade rather than the thing being upgraded.
func TestConsoleIngressLegacyTLSListStillRenders(t *testing.T) {
	doc := consoleIngress(t, helmTemplate(t, ingressOn, ingressHost,
		`--set-json=console.ingress.tls=[{"secretName":"legacy","hosts":["old.example.com"]}]`))
	if !strings.Contains(doc, "secretName: legacy") || !strings.Contains(doc, "old.example.com") {
		t.Fatalf("legacy list form of tls must render verbatim:\n%s", doc)
	}
}

// Two configurations that must FAIL rather than render something broken.
func TestConsoleIngressGuards(t *testing.T) {
	// a hostname cannot be guessed
	if msg := helmTemplateErr(t, ingressOn); !strings.Contains(msg, "console.ingress.host is required") {
		t.Fatalf("missing host must fail naming the value, got:\n%s", msg)
	}
	// the SPA is embedded with an absolute asset base, so a sub-path routes
	// correctly and then renders a blank page — refuse at render time rather
	// than at first page load
	msg := helmTemplateErr(t, ingressOn, ingressHost, "--set=console.ingress.path=/console")
	if !strings.Contains(msg, `console.ingress.path must be "/"`) {
		t.Fatalf("non-root path must fail with the root-hosting explanation, got:\n%s", msg)
	}
}

// The scrape templates are DEFAULT-DISABLED: neither VMServiceScrape nor
// ServiceMonitor is a built-in kind, and rendering one without its CRD fails the
// whole install.
func TestMetricsScrapeTemplatesAreOptIn(t *testing.T) {
	out := helmTemplate(t)
	for _, forbidden := range []string{"kind: VMServiceScrape", "kind: ServiceMonitor", "kind: VMRule"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("%s must not render by default", forbidden)
		}
	}
	on := helmTemplate(t,
		"--set", "metrics.vmServiceScrape.enabled=true",
		"--set", "metrics.serviceMonitor.enabled=true",
		"--set", "metrics.rules.enabled=true")
	for _, want := range []string{"kind: VMServiceScrape", "kind: ServiceMonitor", "kind: VMRule"} {
		if !strings.Contains(on, want) {
			t.Fatalf("%s did not render when enabled", want)
		}
	}
	// the scrape selects the manager Service by label, so that label must exist
	if !strings.Contains(on, "app.kubernetes.io/name: agentops-manager") {
		t.Fatal("the manager Service must carry the label the scrape selects")
	}
}

// ---- chart-generated credentials --------------------------------------------

// The credentials the chart can generate, and the key each carries.
var generatedCredentials = []struct{ name, key string }{
	{"agentops-adapter-token", "token"},
	{"agentops-console-console", "uiToken"},
	{"agentops-control-plane-token", "token"},
	{"agentops-state-read-token", "token"},
}

// secretDoc returns the rendered Secret of that name, or "" if none was emitted.
func secretDoc(rendered, name string) string {
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "kind: Secret") && strings.Contains(doc, "name: "+name+"\n") {
			return doc
		}
	}
	return ""
}

// An explicitly configured token must WIN over whatever history the namespace
// holds. It used to lose: the existing-Secret branch was tested first, so on any
// install that already had a token the setting was accepted, documented and
// silently ignored — the worst shape a setting can have.
func TestExplicitTokensAreRendered(t *testing.T) {
	out := helmTemplate(t,
		"--set", "console.auth.uiToken=pinned-ui-token",
		"--set", "adapterAuth.token=pinned-master-token",
		"--set", "controlPlaneAuth.token=pinned-control-plane-token")
	for _, c := range []struct{ secret, key, want string }{
		{"agentops-console-console", "uiToken", "pinned-ui-token"},
		{"agentops-adapter-token", "token", "pinned-master-token"},
		{"agentops-control-plane-token", "token", "pinned-control-plane-token"},
	} {
		doc := secretDoc(out, c.secret)
		if doc == "" {
			t.Fatalf("%s was not rendered", c.secret)
		}
		want := c.key + ": " + base64.StdEncoding.EncodeToString([]byte(c.want))
		if !strings.Contains(doc, want) {
			t.Fatalf("%s must carry the configured value (%s):\n%s", c.secret, want, doc)
		}
	}
}

// THE property this whole mechanism exists for: no renderer, cluster or not,
// ever proposes a fresh credential on the upgrade path. `lookup` returns empty
// wherever there is no cluster, so a template that could generate on upgrade
// does not merely SHOW a new token in a diff — piped to apply, it sets one,
// signing every browser out and invalidating every derived adapter token.
func TestUpgradeRendersNoGeneratedCredential(t *testing.T) {
	out := helmTemplate(t, "--is-upgrade")
	for _, c := range generatedCredentials {
		if doc := secretDoc(out, c.name); doc != "" {
			t.Fatalf("an upgrade with no explicit value must render no Secret, got:\n%s", doc)
		}
	}
}

// ...and the counterpart: an EXPLICIT value renders on upgrade too, because that
// is the path by which changing it takes effect. Install-only applies to the
// generated case alone.
func TestExplicitTokensRenderOnUpgrade(t *testing.T) {
	out := helmTemplate(t, "--is-upgrade",
		"--set", "console.auth.uiToken=rotated-ui",
		"--set", "adapterAuth.token=rotated-master",
		"--set", "controlPlaneAuth.token=rotated-control-plane",
		"--set", "stateReadAuth.token=rotated-state-read")
	for _, c := range generatedCredentials {
		if secretDoc(out, c.name) == "" {
			t.Fatalf("%s must render on upgrade when configured explicitly", c.name)
		}
	}
}

// An install generates every one of them, and each MUST carry the keep
// policy: not rendering on upgrade is only safe because the object survives
// leaving the manifest. Verified against helm — an unannotated resource
// dropped from the manifest is deleted, so this annotation is load-bearing
// rather than decorative.
func TestInstallGeneratesEveryCredentialAndKeepsThem(t *testing.T) {
	out := helmTemplate(t)
	for _, c := range generatedCredentials {
		doc := secretDoc(out, c.name)
		if doc == "" {
			t.Fatalf("%s must be generated on install", c.name)
		}
		if !strings.Contains(doc, "helm.sh/resource-policy: keep") {
			t.Fatalf("%s must carry the keep policy, or the first upgrade deletes it:\n%s", c.name, doc)
		}
		if !strings.Contains(doc, c.key+": ") {
			t.Fatalf("%s must carry key %q:\n%s", c.name, c.key, doc)
		}
	}
}

// Bringing a whole Secret still means the chart creates NONE — and the name is
// what the Channel references, so a rename cannot silently point the adapter at
// a Secret that is not there.
func TestExistingSecretIsReferencedAndNotCreated(t *testing.T) {
	out := helmTemplate(t,
		"--set", "console.auth.existingSecret=my-console-secret",
		"--set", "adapterAuth.existingSecret=my-adapter-secret",
		"--set", "controlPlaneAuth.existingSecret=my-control-plane-secret",
		"--set", "stateReadAuth.existingSecret=my-state-read-secret")
	for _, c := range generatedCredentials {
		if doc := secretDoc(out, c.name); doc != "" {
			t.Fatalf("no Secret may be created when one is supplied, got:\n%s", doc)
		}
	}
	if secretDoc(out, "my-console-secret") != "" {
		t.Fatal("the supplied Secret must be referenced, never rendered")
	}
	var channel string
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Channel\n") && strings.Contains(doc, "adapter: console") {
			channel = doc
		}
	}
	if channel == "" {
		t.Fatal("console Channel not rendered")
	}
	if !strings.Contains(channel, "name: my-console-secret") {
		t.Fatalf("the Channel must reference the supplied Secret by name:\n%s", channel)
	}
}

// The credential tests above all assert on the Secret alone. None of them
// parses the manager Deployment to check it actually carries
// CONTROL_PLANE_TOKEN wired via secretKeyRef to that Secret's name — a
// refactor of deployment.yaml dropping the env var, or pointing it at the
// wrong Secret (adapterAuth's, say), would pass every one of them.
func TestControlPlaneTokenEnvWiresToItsOwnSecret(t *testing.T) {
	want := func(secret string) string {
		return "name: CONTROL_PLANE_TOKEN\n              valueFrom:\n                secretKeyRef:\n                  name: " + secret + "\n                  key: token"
	}
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	if deploy == "" {
		t.Fatal("manager Deployment not rendered")
	}
	if !strings.Contains(deploy, want("agentops-control-plane-token")) {
		t.Fatalf("manager Deployment must wire CONTROL_PLANE_TOKEN to the default Secret:\n%s", deploy)
	}

	renamed := findDocByKindAndMetaName(helmTemplate(t, "--set", "controlPlaneAuth.secretName=test"), "Deployment", "agentops-manager")
	if !strings.Contains(renamed, want("test")) {
		t.Fatalf("CONTROL_PLANE_TOKEN must follow controlPlaneAuth.secretName:\n%s", renamed)
	}

	existing := findDocByKindAndMetaName(helmTemplate(t, "--set", "controlPlaneAuth.existingSecret=my-control-plane-secret"), "Deployment", "agentops-manager")
	if !strings.Contains(existing, want("my-control-plane-secret")) {
		t.Fatalf("CONTROL_PLANE_TOKEN must follow controlPlaneAuth.existingSecret:\n%s", existing)
	}
	// ADAPTER_TOKEN must still point at its own Secret, never the control
	// plane's — the two credentials stay isolated end to end, not just at
	// the Secret level.
	if !strings.Contains(deploy, "name: ADAPTER_TOKEN\n              valueFrom:\n                secretKeyRef:\n                  name: agentops-adapter-token") {
		t.Fatalf("ADAPTER_TOKEN must still reference its own Secret:\n%s", deploy)
	}
}

// state-store-generic-contract D-6: a caller holding stateReadAuth's token must
// reach /state/* alone, so it is never derived from or equal to either other
// credential. Mirrors TestControlPlaneTokenEnvWiresToItsOwnSecret for the third
// credential, and the equal-token refusal state-read-auth.yaml adds beside
// control-plane-auth.yaml's own (which checks only against adapterAuth).
func TestStateReadTokenMustDifferFromTheOtherTwoCredentials(t *testing.T) {
	if out := helmTemplateErr(t,
		"--set", "stateReadAuth.token=same",
		"--set", "adapterAuth.token=same"); !strings.Contains(out, "stateReadAuth.token must differ from adapterAuth.token") {
		t.Fatalf("the render must refuse a stateReadAuth token equal to adapterAuth's, naming both:\n%s", out)
	}
	if out := helmTemplateErr(t,
		"--set", "stateReadAuth.token=same",
		"--set", "controlPlaneAuth.token=same"); !strings.Contains(out, "stateReadAuth.token must differ from controlPlaneAuth.token") {
		t.Fatalf("the render must refuse a stateReadAuth token equal to controlPlaneAuth's, naming both:\n%s", out)
	}
	// Three distinct values render cleanly.
	out := helmTemplate(t,
		"--set", "stateReadAuth.token=state-value",
		"--set", "adapterAuth.token=adapter-value",
		"--set", "controlPlaneAuth.token=control-plane-value")
	if secretDoc(out, "agentops-state-read-token") == "" {
		t.Fatal("agentops-state-read-token was not rendered")
	}
}

// conversation-commands D-a: the console cannot hold env of its own, so its
// copy of the command credential is a second key on its OWN Secret, written
// by console.yaml re-deriving the value command-auth.yaml's own template
// computes — never a value shared across the two templates in one render,
// since `lookup` cannot see a sibling template's not-yet-applied output.
// Pinned on both an install and an upgrade, because the upgrade path is the
// one where a stale written copy could silently diverge from a rotated
// explicit value.
func TestConsoleCommandTokenCopyMatchesCommandAuthSecret(t *testing.T) {
	assertCopiesMatch := func(t *testing.T, out string) {
		t.Helper()
		commandDoc := secretDoc(out, "agentops-command-token")
		if commandDoc == "" {
			t.Fatalf("agentops-command-token was not rendered:\n%s", out)
		}
		consoleDoc := secretDoc(out, "agentops-console-console")
		if consoleDoc == "" {
			t.Fatalf("agentops-console-console was not rendered:\n%s", out)
		}
		want := "token: " + base64.StdEncoding.EncodeToString([]byte("pinned-command-token"))
		if !strings.Contains(commandDoc, want) {
			t.Fatalf("agentops-command-token must carry the configured value (%s):\n%s", want, commandDoc)
		}
		wantCopy := "commandToken: " + base64.StdEncoding.EncodeToString([]byte("pinned-command-token"))
		if !strings.Contains(consoleDoc, wantCopy) {
			t.Fatalf("the console's Secret must carry the SAME value as a copy (%s):\n%s", wantCopy, consoleDoc)
		}
	}

	t.Run("install", func(t *testing.T) {
		assertCopiesMatch(t, helmTemplate(t, "--set", "commandAuth.token=pinned-command-token"))
	})
	// An upgrade with the value rotated explicitly still carries both copies,
	// and they still agree — the case console.yaml's own `fail` guard exists
	// to catch is a copy that STOPS agreeing, never one correctly re-derived
	// from a changed explicit value.
	t.Run("upgrade", func(t *testing.T) {
		assertCopiesMatch(t, helmTemplate(t, "--is-upgrade", "--set", "commandAuth.token=pinned-command-token"))
	})
}

func TestStateReadTokenEnvWiresToItsOwnSecret(t *testing.T) {
	want := func(secret string) string {
		return "name: STATE_READ_TOKEN\n              valueFrom:\n                secretKeyRef:\n                  name: " + secret + "\n                  key: token"
	}
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	if deploy == "" {
		t.Fatal("manager Deployment not rendered")
	}
	if !strings.Contains(deploy, want("agentops-state-read-token")) {
		t.Fatalf("manager Deployment must wire STATE_READ_TOKEN to the default Secret:\n%s", deploy)
	}

	renamed := findDocByKindAndMetaName(helmTemplate(t, "--set", "stateReadAuth.secretName=test"), "Deployment", "agentops-manager")
	if !strings.Contains(renamed, want("test")) {
		t.Fatalf("STATE_READ_TOKEN must follow stateReadAuth.secretName:\n%s", renamed)
	}

	existing := findDocByKindAndMetaName(helmTemplate(t, "--set", "stateReadAuth.existingSecret=my-state-read-secret"), "Deployment", "agentops-manager")
	if !strings.Contains(existing, want("my-state-read-secret")) {
		t.Fatalf("STATE_READ_TOKEN must follow stateReadAuth.existingSecret:\n%s", existing)
	}
}

func splitDocs(rendered string) []string {
	return strings.Split(rendered, "\n---\n")
}

func stripComments(doc string) string {
	var kept []string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// findDocByKindAndName returns the comment-stripped rendered doc whose OWN
// kind line (immediately followed by metadata:, never a binding's nested
// roleRef.kind) matches kind and name. Fails naming both when none renders.
func findDocByKindAndName(t *testing.T, rendered, kind, name string) string {
	t.Helper()
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "kind: "+kind+"\nmetadata:") && strings.Contains(doc, "name: "+name) {
			return stripComments(doc)
		}
	}
	t.Fatalf("no %s named %s rendered", kind, name)
	return ""
}

// ---- kubernetes events lane -------------------------------------------------

// The events adapter now reads pods and replicasets to resolve an event's
// workload and to re-check liveness. The operator grants adapters nothing, so
// the chart is the only place that grant can come from — and if it silently
// went missing the adapter would report Ready=False forever.
func TestEventsAdapterRBACCoversPodsAndReplicaSets(t *testing.T) {
	for _, mode := range []struct{ name, flag, kind string }{
		{"cluster-wide", "true", "ClusterRole"},
		{"namespaced", "false", "Role"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			out := helmTemplate(t, "--set", "kubernetes.enabled=true",
				"--set", "kubernetes.eventsAdapter.rbac.clusterWide="+mode.flag)

			found := findDocByKindAndName(t, out, mode.kind, "agentops-signal-k8s-events-events")
			for _, needle := range []string{`resources: ["events"]`, `resources: ["pods"]`, `resources: ["replicasets"]`} {
				if !strings.Contains(found, needle) {
					t.Errorf("%s missing %s\n%s", mode.kind, needle, found)
				}
			}
		})
	}
}

// Drain awareness needs a nodes grant, and ONLY the cluster-wide ClusterRole
// can carry it — nodes are cluster-scoped, so a namespaced Role has no
// equivalent. Pinned as its own test: this grant differs from the
// pods/replicasets one above in exactly this respect, and a namespaced
// install losing (or gaining) it must fail a test naming that difference,
// not the pods/replicasets one.
func TestEventsAdapterRBACGrantsNodesOnlyClusterWide(t *testing.T) {
	clusterWide := helmTemplate(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.eventsAdapter.rbac.clusterWide=true")
	role := findDocByKindAndName(t, clusterWide, "ClusterRole", "agentops-signal-k8s-events-events")
	if !strings.Contains(role, `resources: ["nodes"]`) {
		t.Errorf("the cluster-wide ClusterRole must grant nodes (drain awareness):\n%s", role)
	}

	namespaced := helmTemplate(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.eventsAdapter.rbac.clusterWide=false")
	nsRole := findDocByKindAndName(t, namespaced, "Role", "agentops-signal-k8s-events-events")
	if strings.Contains(nsRole, `"nodes"`) {
		t.Errorf("a namespaced Role must NOT grant nodes — they are cluster-scoped:\n%s", nsRole)
	}
}

// Grouping by pod name is what produced hundreds of conversations: pod names
// are unique per replica and regenerated on every rollout. Workload-keyed
// correlation now lives in the adapter's own initiationId minting
// (<source>@<namespace>/<workload>, owner-reference resolved), never in a
// chart-rendered grouping value — the manager carries no grouping policy at
// all. cooldownHours is pinned explicit at 0 because the adapter's own
// pending/dwell queue is already the cooldown window; the CRD's 6h
// default would otherwise drop every repeat post of a persisting problem.
func TestEventsSourceCarriesExplicitZeroCooldownNoGrouping(t *testing.T) {
	out := helmTemplate(t, "--set", "kubernetes.enabled=true")
	src := eventsSourceDoc(t, out)
	if !strings.Contains(src, "cooldownHours: 0") {
		t.Fatalf("the events source must pin cooldownHours to 0:\n%s", src)
	}
	for _, retired := range []string{"grouping:", "signatureLabels", "windowDays"} {
		if strings.Contains(src, retired) {
			t.Fatalf("the events source must carry no %s, grouping is adapter-side now:\n%s", retired, src)
		}
	}
}

// The default rule set's SHAPE is what keeps it safe, and the shape is what a
// well-meaning edit breaks. Pin the invariants, not the tuning: the numbers
// should stay editable without anyone having to re-derive these properties.
func TestDefaultRulesShape(t *testing.T) {
	out := helmTemplate(t, "--set", "kubernetes.enabled=true")
	src := eventsSourceDoc(t, out)
	assertPastTenseReasonsNeverDwell(t, src)
	assertEvictedDroppedWithSubstitutes(t, src)
	assertLastRuleIsUndwelledCatchAll(t, src)
	assertNodeConditionRuleIsNodeKind(t, src)
}

// assertNodeConditionRuleIsNodeKind: the shipped node-condition rule (tier 3)
// must match kind="Node" — otherwise NodeNotReady, which the node lifecycle
// controller stamps on every POD scheduled on the affected node, fires once
// per workload at `for: 0` with no chance to notice a rolling reboot's node
// coming back in the next few seconds. Pinned separately from the
// Evicted-substitutes assertion below: that one is about WHICH reasons this
// rule carries, this one is about WHAT KIND it is scoped to, and the two must
// be free to be re-tuned independently of each other.
func assertNodeConditionRuleIsNodeKind(t *testing.T, src string) {
	t.Helper()
	line := ruleLineContaining(src, "NodeNotReady")
	if line == "" {
		t.Fatal("NodeNotReady is not covered by any rule")
	}
	if !strings.Contains(line, `kind="Node"`) {
		t.Fatalf("the node-condition rule must match kind=\"Node\", so a pod-level "+
			"NodeNotReady falls to the catch-all's dwell and liveness re-check "+
			"instead of firing per workload at for: 0, got rule:\n%s", line)
	}
}

// assertPastTenseReasonsNeverDwell: reasons describing something that
// ALREADY happened must never dwell — a re-check would find the healthy
// replacement and erase the incident.
//
// Evicted is deliberately NOT among them: it is dropped outright, not given
// a dwell. The two are different failures — a dwell would erase the incident
// silently, whereas the drop is justified by the reasons that report the
// same incident from the cause end and the consequence end (see below).
func assertPastTenseReasonsNeverDwell(t *testing.T, src string) {
	t.Helper()
	pastTense := []string{"OOMKilling", "SystemOOM", "BackoffLimitExceeded", "DeadlineExceeded"}
	for _, reason := range pastTense {
		line := ruleLineContaining(src, reason)
		if line == "" {
			t.Errorf("past-tense reason %q is not covered by any rule", reason)
			continue
		}
		if !strings.Contains(line, `for: "0"`) {
			t.Errorf("past-tense reason %q must carry for: \"0\", got rule:\n%s", reason, line)
		}
	}
}

// assertEvictedDroppedWithSubstitutes: the drop is only defensible while
// BOTH substitutes survive. Pinned together so a later edit re-tuning node
// pressure or FailedScheduling cannot silently leave eviction unreported
// from every direction at once.
func assertEvictedDroppedWithSubstitutes(t *testing.T, src string) {
	t.Helper()
	evicted := ruleLineContaining(src, "Evicted")
	if evicted == "" {
		t.Error("Evicted is not covered by any rule")
	} else if !strings.Contains(evicted, "action: drop") {
		t.Errorf("Evicted must be dropped, not dwelled, got rule:\n%s", evicted)
	}
	for _, cause := range []string{"NodeHasMemoryPressure", "NodeHasDiskPressure"} {
		line := ruleLineContaining(src, cause)
		if line == "" || !strings.Contains(line, `for: "0"`) {
			t.Errorf("dropping Evicted requires %q to report the cause at for: \"0\", got rule:\n%s", cause, line)
		}
	}
	if line := ruleLineContaining(src, "FailedScheduling"); line == "" {
		t.Error("dropping Evicted requires FailedScheduling to report pods that fail to come back")
	}
}

// assertLastRuleIsUndwelledCatchAll: the last rule must be a catch-all WITH a
// dwell, or an unanticipated reason is silently discarded instead of verified.
func assertLastRuleIsUndwelledCatchAll(t *testing.T, src string) {
	t.Helper()
	rules := ruleBlocks(src)
	if len(rules) == 0 {
		t.Fatal("no default rules rendered")
	}
	last := rules[len(rules)-1]
	if !strings.Contains(last, "matchers: []") {
		t.Fatalf("the last rule must be a catch-all:\n%s", last)
	}
	if strings.Contains(last, "action: drop") {
		t.Fatalf("the catch-all must never be a drop:\n%s", last)
	}
	if !strings.Contains(last, "for:") {
		t.Fatalf("the catch-all must carry a dwell:\n%s", last)
	}
}

// A maintenance window is opt-in. Muting is the one suppression axis that can
// silence a source without any event matching a rule, so a default that shipped
// one would be a cluster going quiet for reasons nobody configured.
func TestNoMuteWindowsByDefault(t *testing.T) {
	out := helmTemplate(t, "--set", "kubernetes.enabled=true")
	src := stripComments(eventsSourceDoc(t, out))
	for _, needle := range []string{"timeIntervals", "muteTimeIntervals"} {
		if strings.Contains(src, needle) {
			t.Errorf("the default source must declare no %s:\n%s", needle, src)
		}
	}
}

// The chart passes `route` through verbatim, so this pins that the time axis
// actually REACHES the SignalSource — including the location, the field most
// likely to be dropped by a re-spelling and the one whose absence is invisible
// for six months until a daylight-saving change moves the window.
func TestConfiguredMuteWindowReachesTheSource(t *testing.T) {
	out := helmTemplate(t,
		"--set", "kubernetes.enabled=true",
		"--set", "kubernetes.eventsAdapter.source.route.timeIntervals[0].name=nightly",
		"--set", "kubernetes.eventsAdapter.source.route.timeIntervals[0].location=Europe/Kyiv",
		"--set", "kubernetes.eventsAdapter.source.route.timeIntervals[0].times[0].startTime=04:00",
		"--set", "kubernetes.eventsAdapter.source.route.timeIntervals[0].times[0].endTime=04:20",
		"--set", "kubernetes.eventsAdapter.source.route.muteTimeIntervals[0].name=nightly",
		"--set", `kubernetes.eventsAdapter.source.route.muteTimeIntervals[0].matchers[0]=reason="NodeNotReady"`,
	)
	src := stripComments(eventsSourceDoc(t, out))
	for _, needle := range []string{
		"timeIntervals:", "name: nightly", "location: Europe/Kyiv",
		"startTime: \"04:00\"", "endTime: \"04:20\"",
		"muteTimeIntervals:", "NodeNotReady",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("configured window missing %q from the rendered source:\n%s", needle, src)
		}
	}
}

// ---- runtime ownership ------------------------------------------------------

// The substrate is the PARENT's: one AgentRuntime, one runtime ServiceAccount,
// whatever bundles are on. The bundle used to ship its own — which is how two
// runtime identities came to exist, one of them granted everything.
func TestParentOwnsExactlyOneRuntime(t *testing.T) {
	for _, combo := range [][]string{
		nil,
		{"--set", "global.demo.enabled=true"},
		{"--set", "kubernetes.enabled=true"},
		{"--set", "telegram.enabled=true"},
		{"--set", "kubernetes.enabled=true", "--set", "telegram.enabled=true"},
	} {
		t.Run(comboName(combo), func(t *testing.T) {
			assertParentOwnsExactlyOneRuntime(t, combo)
		})
	}
}

// comboName derives a subtest name from a helmTemplate combo: "defaults" for
// none, or the joined --set values otherwise.
func comboName(combo []string) string {
	if len(combo) == 0 {
		return "defaults"
	}
	return strings.Join(combo[1:], ",")
}

// countDocsContaining counts the rendered docs whose text contains needle.
func countDocsContaining(rendered, needle string) int {
	n := 0
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, needle) {
			n++
		}
	}
	return n
}

// assertParentOwnsExactlyOneRuntime renders combo and checks the parent
// still owns exactly one runtime: the claude bundle's own CR plus the
// parent's `default` copy of it, one floor ServiceAccount PER NAMESPACE
// (split-conversation-namespace: "the floor exists on both sides, bound to
// nothing" — the chart splits by default, so the default render here is two
// copies, not one; a single-namespace release still collapses to one), and
// no bundle-named identity anywhere (bindings included).
func assertParentOwnsExactlyOneRuntime(t *testing.T, combo []string) {
	t.Helper()
	out := helmTemplate(t, combo...)
	if n := strings.Count(out, "\nkind: AgentRuntime\n"); n != 2 {
		t.Errorf("want the claude runtime and its default copy, got %d", n)
	}
	if sas := countDocsContaining(out, "kind: ServiceAccount\nmetadata:\n  name: agentops-runtime\n"); sas != 2 {
		t.Errorf("want the floor ServiceAccount in both namespaces (2), got %d", sas)
	}
	if strings.Contains(out, "agentops-runtime-k8s") {
		t.Error("the bundle-named runtime ServiceAccount must not render")
	}
}

// "Bring your own runtime": no runtime renders, but the FLOOR account stays —
// the manager defaults every runtime pod onto it whoever wrote the CR.
//
// Nothing resolves to `default` here, so the default-runtime guard stays quiet:
// it fails only where a route would have needed one.
func TestNoRuntimeDeclaredRendersNoRuntimeObjects(t *testing.T) {
	out := helmTemplate(t, "--set", "claude.enabled=false",
		"--set", "claude.credentialsSecret.token=x")
	// anchored: the CRD document names the kind too, and it ships regardless
	if strings.Contains(out, "\nkind: AgentRuntime\n") {
		t.Error("declaring no runtime must render no AgentRuntime")
	}
	if strings.Contains(out, "name: agentops-claude") {
		t.Error("declaring no runtime must render no credential Secret")
	}
	if !strings.Contains(out, "kind: ServiceAccount\nmetadata:\n  name: agentops-runtime\n") {
		t.Error("the FLOOR account is not part of any runtime and must still render")
	}
}

// The release has ONE idle-TTL number, and it is in the DEFAULTS block. The
// field must be WRITTEN, not omitted: AgentRuntime.spec.idleTtlMinutes carries
// a CRD default of 10, so an omitted field is stored as 10 and the manager
// prefers any non-zero spec value over its own bootstrap default — omitting it
// looks right in the manifest and silently ignores the release's setting.
//
// IT USED TO BE A TOP-LEVEL KEY, which a bundle-shipped runtime could not read,
// so it rendered EMPTY and the CRD default replaced it. That is the failure this
// pins from both ends.
func TestRuntimeIdleTTLComesFromTheDefaults(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.runtimeDefaults.idleTtlMinutes=7")
	if !strings.Contains(out, "idleTtlMinutes: 7") {
		t.Error("the default idleTtlMinutes must reach the runtime a bundle ships")
	}
	if !strings.Contains(out, `value: "7"`) {
		t.Error("the manager's own fallback must read the same number")
	}
	out = helmTemplate(t, "--set", "global.agentops.runtimeDefaults.idleTtlMinutes=7",
		"--set", "claude.idleTtlMinutes=30")
	if !strings.Contains(out, "idleTtlMinutes: 30") {
		t.Error("a runtime stating its own idleTtlMinutes must win")
	}
}

// THE DEFAULT IS NOTHING, AND NO SETTING WIDENS IT.
//
// This replaces a sweep over `global.agentops.runtime.rbacMode`, which rendered
// a named account from a release-wide value. That value is DELETED: it granted
// nothing until a route named the account, so its name described a state the
// runtime was in — the reading that caused the incident it was reverted for.
//
// The property that sweep protected is stronger now and is what this pins: with
// nothing declared, no account carrying any grant exists at all, in any mode,
// under demo or not.
func TestNothingIsGrantedUnlessAnAccountIsDeclared(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unset", nil},
		{"demo mode", []string{"--set", "global.demo.enabled=true"}},
		{"demo mode with the bundle acting", []string{
			"--set", "global.demo.enabled=true", "--set", "kubernetes.allowMutations=true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertNoAccountGrantedWhenNoneDeclared(t, tc.args)
		})
	}
}

// assertNoAccountGrantedWhenNoneDeclared renders args and checks that no
// runtime identity is bound to anything (silence must mean no power) and
// cluster-admin is never bound.
func assertNoAccountGrantedWhenNoneDeclared(t *testing.T, args []string) {
	t.Helper()
	out := helmTemplate(t, args...)
	for _, doc := range strings.Split(out, "\n---") {
		if !strings.Contains(doc, "\nkind: ClusterRoleBinding\n") &&
			!strings.Contains(doc, "\nkind: RoleBinding\n") {
			continue
		}
		// The MCP server's and the adapters' own accounts are not the
		// agent's — an agent reaches the cluster THROUGH the server,
		// which is the point of the second identity.
		if strings.Contains(doc, "name: agentops-mcp-") ||
			strings.Contains(doc, "name: agentops-signal-") ||
			strings.Contains(doc, "name: agentops-adapter-") ||
			strings.Contains(doc, "name: agentops-manager") ||
			strings.Contains(doc, "name: agentops-housekeeping") {
			continue
		}
		if strings.Contains(doc, "name: agentops-runtime") {
			t.Errorf("no runtime identity may be bound to anything when none is "+
				"declared — silence must mean no power:\n%s", doc)
		}
	}
	if strings.Contains(out, "name: cluster-admin") {
		t.Error("cluster-admin must never be bound")
	}
}

// The old key would otherwise be read by nothing, running agents under an
// identity the operator did not choose.
func TestMovedRuntimeSAKeyFails(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "serviceAccounts.runtime=agentops-runtime-k8s")
	if !strings.Contains(msg, "global.agentops.runtimeDefaults.serviceAccountName") {
		t.Fatalf("the failure must name the new key:\n%s", msg)
	}
}

// ---- kubernetes MCP ---------------------------------------------------------

// mcp and mcpServers flip together, so the config's URL always has a Service to
// default onto. The guard exists for the combination that is genuinely broken.
func TestMCPEndpointGuardStillBites(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.mcpServers.enabled=false")
	if !strings.Contains(msg, "mcp.url is required") {
		t.Fatalf("the endpoint guard must name the missing URL:\n%s", msg)
	}
}

// ONE STATED SETTING configures both walls coherently — an agent reaches the
// cluster THROUGH this server, so moving one and not the other leaves the hole
// one indirection along. An explicit readOnly must still recover the separation.
func TestMCPServerFollowsAllowMutations(t *testing.T) {
	readOnly := helmTemplate(t, "--set", "kubernetes.enabled=true")
	if !strings.Contains(readOnly, "- --read-only") {
		t.Error("default posture must be a read-only server")
	}
	if strings.Contains(readOnly, "name: k8s-admin") {
		t.Error("no mutating toolset without a server that registers those tools")
	}

	full := helmTemplate(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.allowMutations=true")
	if strings.Contains(full, "- --read-only") {
		t.Error("allowMutations must yield a write-capable server")
	}
	if !strings.Contains(full, "name: k8s-admin") {
		t.Error("allowMutations must render the mutating toolset with no other value set")
	}
	// The server's account gets the SAME split grant the runtime's does — an
	// agent reaches the cluster THROUGH this server, so leaving it on
	// cluster-admin would have kept the hole one indirection along. The
	// cluster-scoped half is a ClusterRole named for the account.
	if !strings.Contains(full, "name: agentops-mcp-k8s\n") {
		t.Error("allowMutations must yield an acting role for the server account")
	}
	if strings.Contains(full, "name: cluster-admin") {
		t.Error("the MCP server must not be bound to cluster-admin, ever")
	}

	recovered := helmTemplate(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.allowMutations=true",
		"--set", "kubernetes.mcpServers.readOnly=true")
	if !strings.Contains(recovered, "- --read-only") {
		t.Error("an explicit readOnly must win over the derivation")
	}
	if !strings.Contains(recovered, "name: k8s-admin") {
		t.Error("the toolset is a SIBLING of the server's flag, not a consequence — an explicit " +
			"readOnly must not un-render what allowMutations stated")
	}
}

// Collapsing the two identities removes the only thing this component adds
// over kubectl. The guard now compares against the release-wide SA.
func TestMCPServerRefusesTheRuntimeIdentity(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.mcpServers.serviceAccountName=agentops-runtime")
	if !strings.Contains(msg, "global.agentops.runtime.serviceAccountName") {
		t.Fatalf("the guard must name the global key:\n%s", msg)
	}
}

// Purely additive, default []. A release setting nothing must render exactly
// today's ClusterRole — no extension marker anywhere in it.
func TestMCPServerExtraReadRulesDefaultRendersNothingExtra(t *testing.T) {
	out := helmTemplate(t, "--set", "kubernetes.enabled=true")
	if strings.Contains(out, "example.com") || strings.Contains(out, "vmrules") {
		t.Error("default extraReadRules must render no extra rule")
	}
}

// One valid entry must render under BOTH rbac modes, identically — an
// extension granted under readonly is the same rule set it would be under
// full, matching how the two branches already share runtimeReadRules.
func TestMCPServerExtraReadRulesRenderedUnderBothRbacModes(t *testing.T) {
	extra := `--set-json=kubernetes.mcpServers.rbac.extraReadRules=[{"apiGroups":["operator.victoriametrics.com"],"resources":["vmrules"],"verbs":["get","list","watch"]}]`

	readonly := helmTemplate(t, "--set", "kubernetes.enabled=true", extra)
	if !strings.Contains(readonly, `apiGroups: ["operator.victoriametrics.com"]`) {
		t.Error("the extra rule must render under the readonly ClusterRole")
	}

	full := helmTemplate(t, "--set", "kubernetes.enabled=true",
		"--set", "kubernetes.allowMutations=true", extra)
	if !strings.Contains(full, `apiGroups: ["operator.victoriametrics.com"]`) {
		t.Error("the extra rule must render under the full ClusterRole too")
	}
}

// The five rejected shapes design.md names, each FAILING the render and
// naming the offending entry — mechanical, not documentation alone.
func TestMCPServerExtraReadRulesRejectsEachGuardedShape(t *testing.T) {
	cases := []struct {
		name string
		rule string
		want string
	}{
		{
			name: "verb outside get/list/watch",
			rule: `[{"apiGroups":["apps"],"resources":["deployments"],"verbs":["patch"]}]`,
			want: `sets verb "patch", outside get/list/watch`,
		},
		{
			name: "core group's secrets",
			rule: `[{"apiGroups":[""],"resources":["secrets"],"verbs":["get"]}]`,
			want: `pairs the core apiGroup with the "secrets" resource`,
		},
		{
			name: "wildcard apiGroups",
			rule: `[{"apiGroups":["*"],"resources":["pods"],"verbs":["get"]}]`,
			want: `names "*" in apiGroups or resources`,
		},
		{
			name: "wildcard resources",
			rule: `[{"apiGroups":["apps"],"resources":["*"],"verbs":["get"]}]`,
			want: `names "*" in apiGroups or resources`,
		},
		{
			name: "rbac.authorization.k8s.io",
			rule: `[{"apiGroups":["rbac.authorization.k8s.io"],"resources":["clusterroles"],"verbs":["get"]}]`,
			want: `lists apiGroup "rbac.authorization.k8s.io"`,
		},
		{
			name: "rbac.authorization.k8s.io beside another group",
			rule: `[{"apiGroups":["apps","rbac.authorization.k8s.io"],"resources":["clusterroles"],"verbs":["get"]}]`,
			want: `lists apiGroup "rbac.authorization.k8s.io"`,
		},
		{
			name: "agentops.dev",
			rule: `[{"apiGroups":["agentops.dev"],"resources":["pipelines"],"verbs":["get"]}]`,
			want: `lists apiGroup "agentops.dev"`,
		},
		{
			name: "agentops.dev beside another group",
			rule: `[{"apiGroups":["apps","agentops.dev"],"resources":["pipelines"],"verbs":["get"]}]`,
			want: `lists apiGroup "agentops.dev"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := helmTemplateErr(t, "--set", "kubernetes.enabled=true",
				"--set-json=kubernetes.mcpServers.rbac.extraReadRules="+tc.rule)
			if !strings.Contains(msg, "mcpServers.rbac.extraReadRules[0]") {
				t.Errorf("the failure must name the entry:\n%s", msg)
			}
			if !strings.Contains(msg, tc.want) {
				t.Errorf("want error containing %q, got:\n%s", tc.want, msg)
			}
		})
	}
}

// ---- kubernetes wiring ------------------------------------------------------

// bundlePipelines returns the Pipelines the BUNDLE rendered, by name. Anchored
// on the bundle label: an install-declared Pipeline carries
// app.kubernetes.io/name: agentops, and the CRD document names the kind too.
func bundlePipelines(rendered string) map[string]string {
	return labelledPipelines(rendered, "agentops-kubernetes")
}

// labelledPipelines returns the Pipelines a given BUNDLE rendered, keyed by
// name. Keying on the bundle label rather than on the kind alone is what keeps
// these assertions honest once more than one bundle ships wiring: a route the
// install declared under the parent's `pipelines:` must never be mistaken for
// one the bundle shipped, or "the bundle renders no Pipeline" passes for the
// wrong reason.
func labelledPipelines(rendered, label string) map[string]string {
	out := map[string]string{}
	for _, doc := range splitDocs(rendered) {
		if !strings.Contains(doc, "\nkind: Pipeline\n") ||
			!strings.Contains(doc, "app.kubernetes.io/name: "+label) {
			continue
		}
		i := strings.Index(doc, "metadata:\n  name: ")
		if i < 0 {
			continue
		}
		rest := doc[i+len("metadata:\n  name: "):]
		out[strings.TrimSpace(rest[:strings.Index(rest, "\n")])] = stripComments(doc)
	}
	return out
}

func pipelineNames(rendered string) []string {
	var names []string
	for n := range bundlePipelines(rendered) {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// The default-off rule is the load-bearing half of "a bundle may ship wiring":
// enabling this bundle for its adapter and profile must never silently add a
// route beside the one the install declared under the parent's `pipelines:`.
func TestBundleShipsNoWiringUnlessAsked(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default install", nil},
		{"bundle enabled directly", []string{"--set", "kubernetes.enabled=true"}},
		{"wiring declined under demo", []string{
			"--set", "global.demo.enabled=true",
			"--set", "kubernetes.wiringEnabled=false"}},
		{"no profile, no route", []string{
			"--set", "global.demo.enabled=true",
			"--set", "kubernetes.profile.enabled=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pipelineNames(helmTemplate(t, tc.args...)); len(got) != 0 {
				t.Errorf("the bundle must render no Pipeline here, got %v", got)
			}
		})
	}
}

// Declining the route must cost nothing else — the opt-out in docs/CHANGELOG.md is
// one value, and it has to leave a bundle that still watches, profiles and tools.
func TestDecliningWiringLeavesTheRestOfTheBundle(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true",
		"--set", "kubernetes.wiringEnabled=false")
	for _, needle := range []string{
		"kind: SignalAdapter", "name: cluster-events", "kind: AgentProfile",
		"name: k8s-engineer", "kind: MCPConfig", "name: k8s-observability",
	} {
		if !strings.Contains(out, needle) {
			t.Errorf("declining wiring must not remove %q", needle)
		}
	}
}

// Demo mode's whole promise is one flag and a working install. Before this it
// rendered an events lane, a profile and tooling that answered nothing.
func TestDemoModeWiresTheObservingRoute(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines")
	pipes := bundlePipelines(out)
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-observe" {
		t.Fatalf("demo mode must render exactly k8s-observe, got %v", got)
	}
	doc := pipes["k8s-observe"]
	for _, needle := range []string{
		"name: k8s-engineer",      // the bundle's profile
		"name: cluster-events",    // claims the bundle's source
		"name: agentops-observe",  // built-in reads
		"name: k8s-observability", // cluster reads
		"name: k8s-api",           // the MCPConfig
	} {
		if !strings.Contains(doc, needle) {
			t.Errorf("the observing route must bind %q:\n%s", needle, doc)
		}
	}
	if strings.Contains(doc, "name: k8s-admin") {
		t.Errorf("the observing route must NOT bind the mutating toolset:\n%s", doc)
	}
}

// demo-dual-wiring-showcase: under coordinator mode, demo mode ALSO renders a
// plain Pipeline (k8s-observe-pipeline) beside the chart-rendered Coordinator
// — the SAME observing route, reused rather than duplicated, so a demo
// install exhibits both of the product's wiring primitives at once.
func TestDemoModeAlsoShowcasesAPlainPipelineUnderCoordinator(t *testing.T) {
	// 1. Demo defaults (coordinator mode, left unset) render both the
	// Coordinator and the showcase Pipeline.
	out := helmTemplate(t, "--set", "global.demo.enabled=true")
	findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	pipes := bundlePipelines(out)
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-observe-pipeline" {
		t.Fatalf("demo defaults must render exactly k8s-observe-pipeline, got %v", got)
	}
	doc := pipes["k8s-observe-pipeline"]
	for _, needle := range []string{
		"name: k8s-engineer",   // the SAME observing route's profile
		"name: cluster-events", // claims the bundle's source
		"- name: console",      // and the console's
		"name: k8s-observability",
	} {
		if !strings.Contains(doc, needle) {
			t.Errorf("the showcase route must bind %q:\n%s", needle, doc)
		}
	}
	if strings.Contains(doc, "name: k8s-admin") {
		t.Errorf("the showcase route must NOT bind the mutating toolset:\n%s", doc)
	}

	// 2. An explicit false declines it, leaving the Coordinator alone.
	out = helmTemplate(t, "--set", "global.demo.enabled=true",
		"--set", "global.demo.wiringShowcase=false")
	findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if got := pipelineNames(out); len(got) != 0 {
		t.Errorf("wiringShowcase=false must render no showcase Pipeline, got %v", got)
	}

	// 3. An explicit wiringMode=pipelines under demo mode keeps today's
	// single-Pipeline demo: no Coordinator, no showcase, just k8s-observe.
	out = helmTemplate(t, "--set", "global.demo.enabled=true",
		"--set", "global.agentops.wiringMode=pipelines")
	if strings.Contains(out, "\nkind: Coordinator\n") {
		t.Errorf("wiringMode=pipelines under demo must render no Coordinator:\n%s", out)
	}
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-observe" {
		t.Errorf("wiringMode=pipelines under demo must render k8s-observe, never the showcase, got %v", got)
	}

	// 4. Outside demo mode the showcase never renders, whatever wiringMode is.
	for _, mode := range []string{"pipelines", "coordinator"} {
		out = helmTemplate(t, "--set", "kubernetes.enabled=true",
			"--set", "global.agentops.wiringMode="+mode)
		if got := pipelineNames(out); len(got) != 0 {
			t.Errorf("a non-demo install (wiringMode=%s) must render no showcase Pipeline, got %v", mode, got)
		}
	}
}

// ONE STATED SETTING, four consistent effects. `allowMutations` drops
// --read-only, widens the server SA and renders k8s-admin; the route that binds
// it has to move with them, or the setting grants a power no route can
// exercise. It is the bundle's OWN value now — the release-wide permission mode
// that used to drive all four named none of them.
func TestAllowMutationsPromotesTheRouteToActing(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.allowMutations=true")
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-operate" {
		t.Fatalf("allowMutations must render exactly k8s-operate, got %v", got)
	}
	doc := bundlePipelines(out)["k8s-operate"]
	for _, needle := range []string{"name: k8s-observability", "name: k8s-admin"} {
		if !strings.Contains(doc, needle) {
			t.Errorf("the acting route must bind %q:\n%s", needle, doc)
		}
	}
}

// Derivation is a default, never a ceiling or a floor: the explicit value
// decides in both directions, exactly as mcpServers.readOnly does.
func TestExplicitRouteValuesBeatTheDerivation(t *testing.T) {
	// acting route asked for under a read-only release
	out := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.pipelines.admin.enabled=true",
		"--set", "kubernetes.pipelines.observe.enabled=false")
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-operate" {
		t.Fatalf("an explicit acting route must render under readonly, got %v", got)
	}
	// ...but it binds no toolset the read-only server never registered
	if doc := bundlePipelines(out)["k8s-operate"]; strings.Contains(doc, "name: k8s-admin") {
		t.Errorf("no ref to a toolset that was not rendered:\n%s", doc)
	}

	// observing route asked for under `full`
	out = helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.allowMutations=true",
		"--set", "kubernetes.pipelines.observe.enabled=true",
		"--set", "kubernetes.pipelines.admin.enabled=false")
	if got := pipelineNames(out); len(got) != 1 || got[0] != "k8s-observe" {
		t.Fatalf("an explicit observing route must win under allowMutations, got %v", got)
	}
}

// A local shell inside the agent's own already-running pod is narrower than
// allowPodExecution's own grant (pods/exec into ANY pod, which already
// exposes every cluster Secret through the kubelet), so the acting route
// binds agentops-shell once that flag is accepted and never before.
func TestAllowPodExecutionAddsShellToTheActingRouteOnly(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.allowMutations=true")
	if doc := bundlePipelines(out)["k8s-operate"]; strings.Contains(doc, "name: agentops-shell") {
		t.Errorf("allowPodExecution unset must leave the acting route without agentops-shell:\n%s", doc)
	}

	out = helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.allowMutations=true",
		"--set", "global.agentops.runtimeDefaults.allowPodExecution=true")
	doc := bundlePipelines(out)["k8s-operate"]
	for _, needle := range []string{"name: k8s-admin", "name: agentops-websearch", "name: agentops-shell"} {
		if !strings.Contains(doc, needle) {
			t.Errorf("allowPodExecution=true must leave the acting route with %q:\n%s", needle, doc)
		}
	}

	out = helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.allowMutations=false",
		"--set", "kubernetes.pipelines.observe.enabled=true",
		"--set", "global.agentops.runtimeDefaults.allowPodExecution=true")
	if doc := bundlePipelines(out)["k8s-observe"]; strings.Contains(doc, "name: agentops-shell") {
		t.Errorf("the observing route must never bind agentops-shell, whatever allowPodExecution is:\n%s", doc)
	}
}

// Under pipelines mode a bundle route claims the console's source and
// channel (chart.md's "THE DEMO WIRES THE CONSOLE"). An AgentCapability
// carries no subscription at all, so nothing claimed it under coordinator
// mode — a known gap until now. The chart-rendered Coordinator claims it
// directly, unconditional on demo mode or any bundle, since console.enabled
// is true by default.
func TestCoordinatorClaimsConsoleWhenEnabled(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator")
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if !strings.Contains(doc, "signalSourceRefs:") || !strings.Contains(doc, "- name: console") {
		t.Errorf("the Coordinator must claim the console source by default:\n%s", doc)
	}
	if !strings.Contains(doc, "channelRefs:") {
		t.Errorf("the Coordinator must bind the console channel for escalation by default:\n%s", doc)
	}

	out = helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "console.enabled=false",
		"--set", "global.agentops.console.signalSource=",
		"--set", "global.agentops.console.channel=")
	doc = findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if strings.Contains(doc, "console") {
		t.Errorf("console disabled must leave no console reference on the Coordinator:\n%s", doc)
	}

	// An operator's own coordinator.channels still renders, deduped against
	// the console claim rather than doubled.
	out = helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.channels[0]=ops-alerts",
		"--set", "coordinator.channels[1]=console")
	doc = findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	_, channelsBlock, ok := strings.Cut(doc, "channelRefs:\n")
	if !ok {
		t.Fatalf("no channelRefs rendered:\n%s", doc)
	}
	channelsBlock, _, _ = strings.Cut(channelsBlock, "\n  agents:")
	if strings.Count(channelsBlock, "- name: console") != 1 {
		t.Errorf("the console claim must dedup against an operator's own channels list, got:\n%s", channelsBlock)
	}
	if !strings.Contains(channelsBlock, "- name: ops-alerts") {
		t.Errorf("an operator's own channel must still render:\n%s", channelsBlock)
	}
}

// The rendered Coordinator ships a ceiling on its own conversation tree: an
// unset limit means UNLIMITED, and a coordinator once ran 136 turns on one alert
// because nothing bounded it. Each key overrides alone, and 0 or "" switches
// just that one limit off — never rendering a 0 the CRD's minimum refuses.
func TestCoordinatorRendersDefaultLimits(t *testing.T) {
	limits := func(args ...string) string {
		t.Helper()
		out := helmTemplate(t, append([]string{"--set", "global.agentops.wiringMode=coordinator"}, args...)...)
		doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
		_, rest, ok := strings.Cut(doc, "\n  limits:\n")
		if !ok {
			return ""
		}
		block, _, _ := strings.Cut(rest, "\n  agents:")
		return block
	}

	def := limits()
	for _, want := range []string{"maxAgents: 10", "maxTurns: 10", "maxMemberTurns: 10", "maxParallelMembers: 5", `deadline: "2h"`} {
		if !strings.Contains(def, want) {
			t.Errorf("default limits must render %q, got:\n%s", want, def)
		}
	}

	over := limits("--set", "coordinator.limits.maxTurns=4")
	if !strings.Contains(over, "maxTurns: 4") || !strings.Contains(over, "maxAgents: 10") || !strings.Contains(over, `deadline: "2h"`) {
		t.Errorf("one overridden key must leave the other defaults in place, got:\n%s", over)
	}

	off := limits("--set", "coordinator.limits.maxTurns=0", "--set", "coordinator.limits.deadline=")
	if strings.Contains(off, "maxTurns") || strings.Contains(off, "deadline") || !strings.Contains(off, "maxAgents: 10") {
		t.Errorf("0 / empty must switch off only that limit, got:\n%s", off)
	}

	none := limits("--set", "coordinator.limits.maxAgents=0", "--set", "coordinator.limits.maxTurns=0",
		"--set", "coordinator.limits.maxMemberTurns=0", "--set", "coordinator.limits.maxParallelMembers=0",
		"--set", "coordinator.limits.deadline=")
	if none != "" {
		t.Errorf("every limit off must render no limits stanza, got:\n%s", none)
	}
}

// chart-coordinator-workspace: unset, every new coordinator.* workspace value
// renders NOTHING extra on the Coordinator — the acceptance requirement that
// the render stay byte-identical to before this feature existed.
func TestCoordinatorWorkspaceValuesUnsetRenderNothingExtra(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator")
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	for _, absent := range []string{"\n  repositories:", "\n  workingDir:", "\n  persistence:"} {
		if strings.Contains(doc, absent) {
			t.Errorf("unset coordinator workspace values must render no %q, got:\n%s", absent, doc)
		}
	}
}

// A root owning a multi-repository workspace renders `repositories[]` on its
// own Coordinator, never merged with anything — the SAME shape a Pipeline's
// own inline capability would carry (RepositoryEntry's wire fields).
func TestCoordinatorRendersItsOwnRepositories(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.repositories[0].name=app",
		"--set", "coordinator.repositories[0].url=https://example.com/app.git",
		"--set", "coordinator.repositories[1].name=infra",
		"--set", "coordinator.repositories[1].url=git@example.com:org/infra.git",
		"--set", "coordinator.repositories[1].keepGit=false",
		"--set", "coordinator.repositories[1].auth.type=ssh",
		"--set", "coordinator.repositories[1].auth.secretRef.name=infra-deploy-key",
		"--set", "coordinator.workingDir=app",
	)
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	for _, want := range []string{
		"- name: app", `url: "https://example.com/app.git"`,
		"- name: infra", `url: "git@example.com:org/infra.git"`, "keepGit: false",
		"type: ssh", "name: infra-deploy-key", `workingDir: "app"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("repositories/workingDir render must contain %q, got:\n%s", want, doc)
		}
	}
}

// `coordinator.persistence.workspace` renders the SAME claim-or-volume choice
// a Pipeline's own `persistence.workspace` does, and the two spellings stay
// mutually exclusive — they decide WHO renders the claim.
func TestCoordinatorRendersItsOwnWorkspaceClaim(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.persistence.workspace.claimName=agentops-coordinator-workspace")
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if !strings.Contains(doc, "persistence:\n    workspace:\n      claimName: agentops-coordinator-workspace") {
		t.Errorf("the claim must render under persistence.workspace, got:\n%s", doc)
	}

	msg := helmTemplateErr(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.persistence.workspace.claimName=a",
		"--set", "coordinator.persistence.workspace.volumeName=b")
	if !strings.Contains(msg, "mutually exclusive") {
		t.Errorf("claimName and volumeName together must fail the render, got:\n%s", msg)
	}
}

// The manager renders a bound claim for a PIPELINE alone, so a Coordinator
// naming a volume must have its claim rendered by the chart, under the name the
// manager derives, or the root's pods wait on a claim nobody creates.
func TestCoordinatorWorkspaceVolumeRendersTheDerivedClaim(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "global.agentops.conversationNamespace=runs",
		"--set", "coordinator.persistence.workspace.volumeName=pv-root")
	doc := findDocByKindAndName(t, out, "PersistentVolumeClaim", "agentops-agentops-coordinator-workspace")
	var claim corev1.PersistentVolumeClaim
	if err := yaml.UnmarshalStrict([]byte(doc), &claim); err != nil {
		t.Fatalf("claim did not parse: %v\n%s", err, doc)
	}
	if claim.Namespace != "runs" || claim.Spec.VolumeName != "pv-root" {
		t.Errorf("claim namespace/volume = %q/%q, want runs/pv-root", claim.Namespace, claim.Spec.VolumeName)
	}
	if claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != "" {
		t.Errorf("storageClassName must be an explicit empty string, got %v", claim.Spec.StorageClassName)
	}
	if claim.Annotations["helm.sh/resource-policy"] != "keep" {
		t.Errorf("an uninstall must keep the claim, annotations = %v", claim.Annotations)
	}

	out = helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.persistence.workspace.claimName=mine")
	if strings.Contains(out, "agentops-agentops-coordinator-workspace") {
		t.Error("naming an existing claim must render none")
	}
}

// `coordinator.toolsets`/`.mcpConfigs` are ADDITIVE — the root still gets the
// built-in coordination reach it needs to invoke agents[] at all, plus
// whatever an install adds to commit, push or open a pull request.
func TestCoordinatorToolsetsAndMcpConfigsAreAdditive(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.toolsets[0]=agentops-shell",
		"--set", "coordinator.mcpConfigs[0]=agentops-github")
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	for _, want := range []string{"name: agentops-coordinate", "name: agentops-shell", "name: aops-coordinate", "name: agentops-github"} {
		if !strings.Contains(doc, want) {
			t.Errorf("toolsets/mcpConfigs must still carry %q beside the extra binding, got:\n%s", want, doc)
		}
	}
}

// chart-coordinator-workspace: an `agents[]` entry's `workspace` and
// `repoContext` (CoordinatorAgentEntry's two member-sharing fields, beside
// name/description/capabilityRef/coordinatorRef) must render on BOTH ref
// shapes — a capability entry and a nested-coordinator entry alike — or a
// `workspace: shared` member silently keeps its own workspace instead of
// sharing the root's. Asserted on the PARSED Coordinator object, not a
// substring, so a future field rename or indentation change cannot pass by
// accident.
func TestCoordinatorAgentsRenderWorkspaceAndRepoContext(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.agents[0].name=backend",
		"--set", "coordinator.agents[0].description=edits the service code",
		"--set", "coordinator.agents[0].capability=cap-backend",
		"--set", "coordinator.agents[0].workspace=shared",
		"--set", "coordinator.agents[0].repoContext=omit",
		"--set", "coordinator.agents[1].name=nested",
		"--set", "coordinator.agents[1].description=a nested coordinator",
		"--set", "coordinator.agents[1].coordinator=nested-coordinator",
		"--set", "coordinator.agents[1].workspace=shared",
		"--set", "coordinator.agents[1].repoContext=load",
		"--set", "coordinator.agents[2].name=isolated",
		"--set", "coordinator.agents[2].description=keeps its own workspace",
		"--set", "coordinator.agents[2].capability=cap-isolated",
	)
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")

	var co agentopsv1alpha1.Coordinator
	if err := yaml.Unmarshal([]byte(doc), &co); err != nil {
		t.Fatalf("rendered Coordinator did not parse: %v\n%s", err, doc)
	}
	if len(co.Spec.Agents) != 3 {
		t.Fatalf("want 3 agents[] entries, got %d:\n%s", len(co.Spec.Agents), doc)
	}

	backend := co.Spec.Agents[0]
	if backend.Workspace != agentopsv1alpha1.WorkspaceShared {
		t.Errorf("agents[0].workspace = %q, want %q:\n%s", backend.Workspace, agentopsv1alpha1.WorkspaceShared, doc)
	}
	if backend.RepoContext != agentopsv1alpha1.RepoContextOmit {
		t.Errorf("agents[0].repoContext = %q, want %q:\n%s", backend.RepoContext, agentopsv1alpha1.RepoContextOmit, doc)
	}
	if backend.CapabilityRef == nil || backend.CapabilityRef.Name != "cap-backend" {
		t.Errorf("agents[0].capabilityRef = %v, want cap-backend:\n%s", backend.CapabilityRef, doc)
	}

	nested := co.Spec.Agents[1]
	if nested.Workspace != agentopsv1alpha1.WorkspaceShared {
		t.Errorf("agents[1].workspace = %q, want %q:\n%s", nested.Workspace, agentopsv1alpha1.WorkspaceShared, doc)
	}
	if nested.RepoContext != agentopsv1alpha1.RepoContextLoad {
		t.Errorf("agents[1].repoContext = %q, want %q:\n%s", nested.RepoContext, agentopsv1alpha1.RepoContextLoad, doc)
	}
	if nested.CoordinatorRef == nil || nested.CoordinatorRef.Name != "nested-coordinator" {
		t.Errorf("agents[1].coordinatorRef = %v, want nested-coordinator:\n%s", nested.CoordinatorRef, doc)
	}

	// An entry that sets neither field renders neither — the CRD's own
	// `own`/`load` defaults apply, never a chart-written value that would
	// break the byte-identical-output guarantee the moment ANY entry is
	// stated.
	isolated := co.Spec.Agents[2]
	if isolated.Workspace != "" {
		t.Errorf("agents[2].workspace unset must render empty (CRD default applies), got %q:\n%s", isolated.Workspace, doc)
	}
	if isolated.RepoContext != "" {
		t.Errorf("agents[2].repoContext unset must render empty (CRD default applies), got %q:\n%s", isolated.RepoContext, doc)
	}
}

// Two Ready Pipelines on one source is a SUPPORTED shape — sources are
// shareable and sourceConflicts was deleted. Failing the render here would be
// that guard returning one layer up.
func TestBothRoutesRenderWithoutConflict(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.pipelines.observe.enabled=true",
		"--set", "kubernetes.pipelines.admin.enabled=true")
	got := pipelineNames(out)
	if len(got) != 2 || got[0] != "k8s-observe" || got[1] != "k8s-operate" {
		t.Fatalf("both routes must render, got %v", got)
	}
	for _, name := range got {
		if !strings.Contains(bundlePipelines(out)[name], "name: cluster-events") {
			t.Errorf("%s must claim the shared source", name)
		}
	}
}

// A bundle may ship wiring only because every foreign name is values-supplied
// and omitted when unset, and every ref to its own components disappears with
// them. A ref to an object nobody rendered is how an allowlist rots.
func TestWiringNamesOnlyWhatWasRendered(t *testing.T) {
	// The console is deployed by default and the route claims it, so a turnkey
	// install can start a conversation in the surface it just installed.
	bare := bundlePipelines(helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines"))["k8s-observe"]
	if !strings.Contains(bare, "channelRefs:\n    - name: console") {
		t.Errorf("the console must be bound as a channel by default:\n%s", bare)
	}
	if !strings.Contains(bare, "- name: console\n") || !strings.Contains(bare, "signalSourceRefs") {
		t.Errorf("the console's source must be claimed by default:\n%s", bare)
	}

	// A named channel joins the console rather than replacing it.
	named := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.pipelines.channels={home-ops}")
	if doc := bundlePipelines(named)["k8s-observe"]; !strings.Contains(doc, "- name: home-ops") ||
		!strings.Contains(doc, "- name: console") {
		t.Errorf("a named channel must join the console, not replace it:\n%s", doc)
	}

	// Every component the route would reference, turned off at once — INCLUDING
	// the console, whose names the parent must clear when it is not deployed.
	off := helmTemplate(t, "--set", "global.demo.enabled=true", "--set", "global.agentops.wiringMode=pipelines",
		"--set", "kubernetes.mcp.enabled=false",
		"--set", "kubernetes.mcpServers.enabled=false",
		"--set", "global.builtinToolsets.enabled=false",
		"--set", "kubernetes.eventsAdapter.source.create=false",
		"--set", "console.enabled=false",
		"--set", "global.agentops.console.signalSource=",
		"--set", "global.agentops.console.channel=")
	doc := bundlePipelines(off)["k8s-observe"]
	if doc == "" {
		t.Fatal("the route still renders — it is gated on the profile, not on tooling")
	}
	for _, dangling := range []string{"signalSourceRefs", "channelRefs", "toolsets", "mcpConfigs"} {
		if strings.Contains(doc, dangling) {
			t.Errorf("%s must be omitted when nothing rendered it:\n%s", dangling, doc)
		}
	}
}

// The console's identity is duplicated into `global.` so subcharts can read it,
// and Helm cannot derive one value from another — so the render FAILS when the
// two disagree rather than leaving a route claiming a source nothing renders.
func TestConsoleWiringGuard(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "disabled console still published",
			args: []string{"--set", "global.demo.enabled=true", "--set", "console.enabled=false"},
			want: "still names global.agentops.console.signalSource",
		},
		{
			name: "renamed source not republished",
			args: []string{"--set", "global.demo.enabled=true", "--set", "console.signalSourceName=console-k8s"},
			want: "global.agentops.console.signalSource",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := helmTemplateErr(t, tc.args...)
			if !strings.Contains(out, tc.want) {
				t.Errorf("failure must name the value to set, got:\n%s", out)
			}
		})
	}
}

func eventsSourceDoc(t *testing.T, rendered string) string {
	t.Helper()
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "kind: SignalSource") && strings.Contains(doc, "name: cluster-events") {
			return stripComments(doc)
		}
	}
	t.Fatal("no cluster-events SignalSource rendered")
	return ""
}

// ruleBlocks splits the rendered `rules:` list into its entries.
func ruleBlocks(src string) []string {
	_, after, ok := strings.Cut(src, "\n    rules:\n")
	if !ok {
		return nil
	}
	body, _, _ := strings.Cut(after, "\n    severities:")
	var out []string
	for _, chunk := range strings.Split(body, "\n    - ") {
		if strings.TrimSpace(chunk) != "" {
			out = append(out, chunk)
		}
	}
	return out
}

func ruleLineContaining(src, reason string) string {
	for _, block := range ruleBlocks(src) {
		if strings.Contains(block, reason) {
			return block
		}
	}
	return ""
}

// runtimeDoc returns the rendered AgentRuntime document.
func runtimeDoc(t *testing.T, out string) string {
	t.Helper()
	for _, doc := range splitDocs(out) {
		// anchored: the CRD document names the kind too, and ships regardless
		if strings.Contains(doc, "\nkind: AgentRuntime\n") && !strings.Contains(doc, "CustomResourceDefinition") {
			return doc
		}
	}
	t.Fatal("no AgentRuntime rendered")
	return ""
}

// The storage defaults, and the asymmetry between them: the accumulated context
// persists out of the box because losing it silently costs conversational
// history, while a checkout is re-cloned because a stale shared one is worse
// than no cache.
func TestPersistenceDefaultsContextOnWorkspaceOff(t *testing.T) {
	out := helmTemplate(t)

	if !strings.Contains(out, "\n  name: agentops-context\n") {
		t.Error("the context claim must render by default (persistence.context.enabled: true)")
	}
	// The claim's own metadata name, not a bare substring: the workspace-sync
	// init container's image (multi-repo-workspace design D4) is
	// agentops-workspace-sync, which shares this literal's PREFIX and would
	// false-positive a plain Contains the moment that image renders
	// unconditionally (WORKSPACE_SYNC_IMAGE, like CONTEXT_SYNC_IMAGE/
	// EGRESS_PROXY_IMAGE above it).
	if strings.Contains(out, "\n  name: agentops-workspace\n") {
		t.Error("workspace persistence must be OFF by default — a stale shared checkout is worse than a re-clone")
	}
	// THE RUNTIME DECLARES NEITHER VOLUME, and the release-wide claim reaches
	// conversations through the manager's bootstrap default instead. That is
	// what lets two routes on this one runtime persist to two volumes.
	rt := runtimeDoc(t, out)
	for _, key := range []string{"pvcRef", "\n  context:", "\n  workspace:"} {
		if strings.Contains(rt, key) {
			t.Errorf("the rendered AgentRuntime carries %q. Persistence is WIRING and it moved to the "+
				"Pipeline; a runtime declaring a volume is what made two routes on one runtime "+
				"impossible:\n%s", key, rt)
		}
	}
	if !strings.Contains(out, "name: CONTEXT_PVC") {
		t.Error("the manager's CONTEXT_PVC bootstrap default must follow the claim — it is the only " +
			"path the release-wide volume now takes to a conversation")
	}
	if strings.Contains(out, "name: WORKSPACE_PVC") {
		t.Error("WORKSPACE_PVC must not be set when no workspace claim exists")
	}
}

// The opt-out is the whole mitigation for a cluster with no RWX provisioner —
// it must remove the claim AND the reference, or runtime pods still wait on it.
func TestPersistenceOptOutRemovesEverything(t *testing.T) {
	out := helmTemplate(t, "--set", "persistence.context.enabled=false")

	// MATCHED AS A CLAIM, NOT AS A SUBSTRING. `agentops-context` is a prefix of
	// `agentops-context-sync`, the sidecar IMAGE — which the manager's bootstrap
	// env carries whenever any runtime declares context paths, and the reference
	// runtime now does by default. A bare Contains here failed on an install
	// with no claim at all, which is the opposite of what it guards.
	for _, ref := range []string{
		"claimName: agentops-context",
		"name: agentops-context\n",
		"agentops-context\"",
	} {
		if strings.Contains(out, ref) {
			t.Errorf("persistence.context.enabled=false must render no context claim "+
				"and no reference to one; found %q", ref)
		}
	}
	if strings.Contains(out, "name: CONTEXT_PVC") {
		t.Error("persistence.context.enabled=false must not set CONTEXT_PVC")
	}
	if rt := runtimeDoc(t, out); strings.Contains(rt, "pvcRef") {
		t.Errorf("the AgentRuntime must declare no volume at all:\n%s", rt)
	}
}

// THE THREE STORAGE-CLASS STATES, on BOTH volumes.
//
// The `-` case is the one that was previously inexpressible: an ABSENT
// storageClassName is filled in by admission from the cluster's default class,
// which provisions a second volume and leaves the operator's pre-created one
// untouched. An explicit empty string is what declines that, and nothing
// rendered one.
func TestStorageClassConventionOnBothVolumes(t *testing.T) {
	for _, vol := range []struct{ key, claim string }{
		{"context", "agentops-context"},
		{"workspace", "agentops-workspace"},
	} {
		t.Run(vol.key, func(t *testing.T) {
			on := []string{"--set", "persistence." + vol.key + ".enabled=true"}

			// undefined/empty: no field at all, the default provisioner.
			doc := claimDoc(t, helmTemplate(t, on...), vol.claim)
			if strings.Contains(doc, "storageClassName") {
				t.Errorf("an empty class must omit the field entirely:\n%s", doc)
			}

			// a name: that class.
			doc = claimDoc(t, helmTemplate(t, append(append([]string{}, on...),
				"--set", "persistence."+vol.key+".storageClassName=fast-rwx")...), vol.claim)
			if !strings.Contains(doc, `storageClassName: "fast-rwx"`) {
				t.Errorf("a named class must render:\n%s", doc)
			}

			// "-": an EXPLICIT empty string, never an omitted field.
			doc = claimDoc(t, helmTemplate(t, append(append([]string{}, on...),
				"--set", "persistence."+vol.key+`.storageClassName=-`)...), vol.claim)
			if !strings.Contains(doc, `storageClassName: ""`) {
				t.Errorf(`"-" must render an EXPLICIT empty storage class, or admission injects the default class and provisions a second volume:`+"\n%s", doc)
			}
		})
	}
}

// The previously-broken combination: a pre-created volume named on a claim
// whose storage class was left at the shipped default. It bound nothing,
// because there was no spelling of "no storage class" at all.
func TestPreCreatedVolumeIsBindableOnBothVolumes(t *testing.T) {
	for _, vol := range []struct{ key, claim string }{
		{"context", "agentops-context"},
		{"workspace", "agentops-workspace"},
	} {
		t.Run("byName/"+vol.key, func(t *testing.T) {
			doc := claimDoc(t, helmTemplate(t,
				"--set", "persistence."+vol.key+".enabled=true",
				"--set", "persistence."+vol.key+".volumeName=pv-"+vol.key,
				"--set", "persistence."+vol.key+`.storageClassName=-`), vol.claim)

			if !strings.Contains(doc, "volumeName: pv-"+vol.key) {
				t.Errorf("the claim must name the pre-created volume:\n%s", doc)
			}
			if !strings.Contains(doc, `storageClassName: ""`) {
				t.Errorf("the working form must be expressible: name a volume AND decline provisioning:\n%s", doc)
			}
		})

		t.Run("byLabel/"+vol.key, func(t *testing.T) {
			doc := claimDoc(t, helmTemplate(t,
				"--set", "persistence."+vol.key+".enabled=true",
				"--set", `persistence.`+vol.key+`.selector.matchLabels.agentops\.dev/volume=`+vol.key,
				"--set", "persistence."+vol.key+`.storageClassName=-`), vol.claim)

			if !strings.Contains(doc, "selector:") || !strings.Contains(doc, "agentops.dev/volume: "+vol.key) {
				t.Errorf("the claim must carry the selector, for the fleet case naming one volume cannot serve:\n%s", doc)
			}
		})
	}

	// A pre-created volume is by definition not the release's to create.
	out := helmTemplate(t,
		"--set", "persistence.context.volumeName=pv-context",
		"--set", `persistence.context.storageClassName=-`)
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: PersistentVolume\n") {
			t.Fatalf("the chart must render NO PersistentVolume:\n%s", doc)
		}
	}
}

// The values block moved wholesale. Helm never reports an unread values key, so
// a flat `persistence.enabled: false` written for a cluster with no RWX
// provisioner would be silently ignored and provision the claim it declined.
func TestRetiredPersistenceKeysFailTheRender(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "persistence.enabled=false")

	if !strings.Contains(msg, "persistence.enabled") || !strings.Contains(msg, "persistence.context") {
		t.Errorf("the failure must name the retired key and where it moved to:\n%s", msg)
	}
}

// The runtime keys are GONE, not renamed, so a values file that still points
// the runtime at a claim must be told rather than ignored.
//
// The quiet case is the expensive one: an operator who deliberately named a
// claim the chart did not create keeps every signal of success while the
// release-wide claim is used instead, and every conversation on that install
// answers out of the wrong volume.
func TestRetiredRuntimeVolumeKeysFailTheRender(t *testing.T) {
	for _, key := range []string{"contextPvcRef", "homePvcRef", "workspacePvcRef"} {
		t.Run(key, func(t *testing.T) {
			msg := helmTemplateErr(t, "--set", "global.agentops.runtimeDefaults."+key+"=byo-claim")

			if !strings.Contains(msg, key) {
				t.Errorf("the failure must NAME the retired key:\n%s", msg)
			}
			if !strings.Contains(msg, "persistence.context") || !strings.Contains(msg, "pipelines[].persistence") {
				t.Errorf("the failure must name BOTH places the declaration moved to — release-wide "+
					"and per route:\n%s", msg)
			}
		})
	}
}

// A route the chart ships can bind a pre-created volume, and the chart renders
// the claim for it — under the SAME derived name the manager would use, since
// both must spell it identically or the route gets two claims and mounts the
// wrong one.
func TestAChartShippedRouteCanBindItsOwnVolume(t *testing.T) {
	out := helmTemplate(t,
		"--set", "pipelines[0].name=k8s-ops",
		"--set", "pipelines[0].profile=k8s-engineer",
		"--set", "pipelines[0].contextVolume=pv-ops-context")

	var pipeline string
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Pipeline") && strings.Contains(doc, "\n  name: k8s-ops\n") {
			pipeline = doc
		}
	}
	if !strings.Contains(pipeline, "persistence:") || !strings.Contains(pipeline, "volumeName: pv-ops-context") {
		t.Fatalf("the route must carry its own binding:\n%s", pipeline)
	}

	doc := claimDoc(t, out, "agentops-k8s-ops-context")
	if !strings.Contains(doc, "volumeName: pv-ops-context") {
		t.Errorf("the claim must name the pre-created volume:\n%s", doc)
	}
	if !strings.Contains(doc, `storageClassName: ""`) {
		t.Errorf("the claim must decline dynamic provisioning with an EXPLICIT empty class, or "+
			"admission provisions a second volume beside the operator's:\n%s", doc)
	}
	// A route's storage outlives the route, and certainly the release.
	if !strings.Contains(doc, "helm.sh/resource-policy: keep") {
		t.Errorf("the per-route claim must carry the keep policy:\n%s", doc)
	}
	// A pre-created volume is by definition not the release's to create — the
	// per-route path is no exception to that.
	for _, d := range splitDocs(out) {
		if strings.Contains(d, "kind: PersistentVolume\n") {
			t.Fatalf("the chart must render NO PersistentVolume:\n%s", d)
		}
	}
}

// A route naming a claim that already exists creates nothing, at either level.
func TestAChartShippedRouteNamingAClaimRendersNoClaim(t *testing.T) {
	out := helmTemplate(t,
		"--set", "pipelines[0].name=ha-ops",
		"--set", "pipelines[0].profile=ha-engineer",
		"--set", "pipelines[0].contextClaim=team-ha-context")

	if strings.Contains(out, "name: agentops-ha-ops-context") {
		t.Error("naming an EXISTING claim must render nothing — that is what naming it means")
	}
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Pipeline") && strings.Contains(doc, "\n  name: ha-ops\n") {
			if !strings.Contains(doc, "claimName: team-ha-context") {
				t.Errorf("the route must carry the claim it named:\n%s", doc)
			}
		}
	}
}

// claimDoc returns the PersistentVolumeClaim document named `name`.
func claimDoc(t *testing.T, out, name string) string {
	t.Helper()
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: PersistentVolumeClaim") &&
			strings.Contains(doc, "\n  name: "+name+"\n") {
			return doc
		}
	}
	t.Fatalf("no PersistentVolumeClaim named %q rendered", name)
	return ""
}

// Enabling workspace persistence takes ONE value: the claim name is never
// restated by the operator, exactly as context.pvcRef already works.
func TestWorkspacePersistenceIsWiredFromOneValue(t *testing.T) {
	out := helmTemplate(t, "--set", "persistence.workspace.enabled=true")

	if !strings.Contains(out, "\n  name: agentops-workspace\n") {
		t.Error("the workspace claim must render when enabled")
	}
	// Uninstall must never destroy uncommitted agent work.
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "name: agentops-workspace") && strings.Contains(doc, "kind: PersistentVolumeClaim") {
			if !strings.Contains(doc, "helm.sh/resource-policy: keep") {
				t.Error("the workspace claim must carry the keep policy, like the context claim")
			}
		}
	}
	if rt := runtimeDoc(t, out); strings.Contains(rt, "pvcRef") {
		t.Errorf("the AgentRuntime declares no volume, for the workspace as for the context:\n%s", rt)
	}
	if !strings.Contains(out, "name: WORKSPACE_PVC") {
		t.Error("the manager's WORKSPACE_PVC bootstrap default must follow the claim")
	}

	// An existing claim is honored and provisions nothing.
	out = helmTemplate(t, "--set", "persistence.workspace.enabled=true",
		"--set", "persistence.workspace.existingClaim=byo-checkouts")
	if strings.Contains(out, "kind: PersistentVolumeClaim\nmetadata:\n  name: agentops-workspace") {
		t.Error("an existingClaim must provision nothing")
	}
	// The existing claim reaches conversations the one way any release-wide
	// claim does now: the manager's bootstrap default.
	if !strings.Contains(out, "value: \"byo-checkouts\"") {
		t.Error("WORKSPACE_PVC must carry the existing claim")
	}
}

// helmNotes renders the post-install notes, which `helm template` omits.
func helmNotes(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not installed")
	}
	// NOTES render ONLY through `helm install --dry-run`, and helm insists on
	// reaching a cluster for it: `helm template` omits them, and `--show-only`
	// cannot address a non-manifest. So this skips without one rather than
	// failing — the same posture as the missing-helm skip above.
	//
	// The CRDs are not rendered at all now — they live in the chart's crds/
	// directory, which `helm template` and `--dry-run` do not touch. This
	// dry-run install otherwise trips the ownership check against CRDs a real
	// release already owns. The notes do not depend on them.
	cmd := exec.Command("helm", append([]string{"install", "notes-test", chartDir(), "--dry-run"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "cluster unreachable") {
			t.Skip("no cluster reachable; NOTES cannot be rendered")
		}
		t.Fatalf("helm install --dry-run failed: %v\n%s", err, out)
	}
	return string(out)
}

// Durable context must not require distributed storage — but a single-attach
// claim with unpinned runtime pods works until a SECOND conversation schedules
// elsewhere, then fails to attach, far from the setting that caused it. That is
// a note, not a render failure: on a single-node cluster pinning is pointless.
func TestSingleAttachWithoutPinningIsCalledOut(t *testing.T) {
	out := helmNotes(t, "--set", "persistence.context.accessModes={ReadWriteOnce}")
	if !strings.Contains(out, "attached by ONE node") {
		t.Fatal("an unpinned single-attach claim must be called out in the notes")
	}

	// Pinned: the operator has said where runtime pods go, so there is nothing
	// to warn about.
	pinned := helmNotes(t, "--set", "persistence.context.accessModes={ReadWriteOnce}",
		"--set", `global.agentops.runtimeDefaults.nodeSelector.kubernetes\.io/hostname=node-1`)
	if strings.Contains(pinned, "attached by ONE node") {
		t.Fatal("pinning runtime pods resolves it — the warning must go")
	}

	// RWX: many nodes may attach, so the whole concern is absent.
	if strings.Contains(helmNotes(t), "attached by ONE node") {
		t.Fatal("the default RWX claim must not warn")
	}
}

// The notes speak about the bundle's route only where they have something true
// to say. The failure worth pinning is the middle row: an install that declared
// its own claim under the parent's `pipelines:` is fully wired, and telling it
// "nothing answers cluster events yet" sends someone to fix what is not broken.
func TestWiringNotesReadTheActualClaims(t *testing.T) {
	claimsIt := []string{
		"--set", "pipelines[0].name=k8s-ops",
		"--set", "pipelines[0].profile=k8s-engineer",
		"--set", "pipelines[0].signalSources={cluster-events}",
	}
	// A dry-run INSTALL adopts nothing, but helm still refuses cluster-scoped
	// objects another release owns — and these cases are the first to turn the
	// bundle on, whose RBAC is cluster-scoped by default. Nothing in the notes
	// reads it, so switch it off rather than requiring a cluster with no
	// agent-ops release on it.
	noClusterRBAC := []string{
		"--set", "kubernetes.eventsAdapter.rbac.create=false",
		"--set", "kubernetes.mcpServers.rbac.create=false",
	}
	// surface.name defaults to k8s-ops, and the chat SignalSource takes it too —
	// that name is what a claiming pipeline has to list.
	chatSurface := []string{
		"--set", "telegram.enabled=true",
		"--set", "telegram.surface.enabled=true",
		"--set", "telegram.surface.chatId=-100",
		"--set", "telegram.surface.credentials.botToken=x",
	}
	for _, tc := range []struct {
		name          string
		args          []string
		want, notWant []string
	}{
		{"bundle on, nobody claims", []string{"--set", "kubernetes.enabled=true"},
			[]string{"ONE STEP LEFT — nothing answers cluster events"}, nil},
		{"bundle on, the install claims",
			append([]string{"--set", "kubernetes.enabled=true"}, claimsIt...),
			nil, []string{"ONE STEP LEFT — nothing answers cluster events", "claimed TWICE"}},
		{"demo wires it", []string{"--set", "global.demo.enabled=true"},
			[]string{"this release WIRED it", "k8s-observe"},
			[]string{"ONE STEP LEFT — nothing answers cluster events", "claimed TWICE"}},
		{"both claim it — a note, never a failure",
			append([]string{"--set", "global.demo.enabled=true"}, claimsIt...),
			[]string{"claimed TWICE", "k8s-ops"}, nil},
		// The same rule one lane over. telegram genuinely ships no
		// Pipeline, so its prompt stays — but only while nobody has answered it.
		{"chat surface nobody claims", chatSurface,
			[]string{"ONE STEP LEFT — nothing answers yet"}, nil},
		{"chat surface the install claims",
			append(append([]string{}, chatSurface...),
				"--set", "pipelines[0].name=chat",
				"--set", "pipelines[0].profile=k8s-engineer",
				"--set", "pipelines[0].signalSources={k8s-ops}"),
			nil, []string{"ONE STEP LEFT — nothing answers yet"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := helmNotes(t, append(tc.args, noClusterRBAC...)...)
			for _, needle := range tc.want {
				if !strings.Contains(out, needle) {
					t.Errorf("the notes must say %q", needle)
				}
			}
			for _, needle := range tc.notWant {
				if strings.Contains(out, needle) {
					t.Errorf("the notes must NOT say %q", needle)
				}
			}
		})
	}
}

// An install that cannot carry context says so plainly, rather than letting
// every follow-up discover it.
func TestEphemeralInstallSaysConversationsCannotContinue(t *testing.T) {
	out := helmNotes(t, "--set", "persistence.context.enabled=false")
	if !strings.Contains(out, "CANNOT BE CONTINUED") {
		t.Fatal("an install with no durable context volume must say conversations cannot be continued")
	}
	// ...and it names the way to have it without distributed storage.
	if !strings.Contains(out, "single-node") {
		t.Fatal("the notes must name the single-node topology as the remedy")
	}
	if strings.Contains(helmNotes(t), "CANNOT BE CONTINUED") {
		t.Fatal("the default install CAN continue conversations")
	}
}

// ---- home-assistant --------------------------------------------------------------

// haArgs is the smallest enablement that renders every home-assistant component.
func haArgs(extra ...string) []string {
	return append([]string{
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlSecret=ha-control",
		"--set", "home-assistant.homeAssistant.credentials.operatorSecret=ha-operator",
	}, extra...)
}

func haDoc(t *testing.T, rendered, kind, name string) string {
	t.Helper()
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "\nkind: "+kind+"\n") &&
			strings.Contains(doc, "\n  name: "+name+"\n") &&
			strings.Contains(doc, "agentops-home-assistant") {
			return doc
		}
	}
	t.Fatalf("no %s/%s rendered by home-assistant", kind, name)
	return ""
}

// The bundle is off by default and demo mode must never turn it on: every
// component needs an endpoint and a token no demo cluster has.
func TestHaBundleIsOffByDefaultAndUnderDemo(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"demo", []string{"--set", "global.demo.enabled=true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := helmTemplate(t, tc.args...)
			if strings.Contains(out, "agentops-home-assistant") {
				t.Fatal("home-assistant must render nothing here")
			}
		})
	}
}

// The wiring flag DEFAULTS OFF. That default is the load-bearing half of the
// rule that lets a subchart ship wiring at all: enabling the bundle for its
// parts must never silently acquire routes beside the ones the install declared.
func TestHaWiringDefaultsOff(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	// Checked per DOCUMENT, not by substring: the bundle's Secret names contain
	// the route names, so a grep would find itself.
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "\nkind: Pipeline\n") && strings.Contains(doc, "agentops-home-assistant") {
			t.Fatalf("home-assistant.wiringEnabled defaults false:\n%s", doc)
		}
	}
	// ...and the rest of the bundle still renders.
	haDoc(t, out, "AgentProfile", "ha-user")
	haDoc(t, out, "SignalSource", "ha-logs")
}

// BOTH routes claim the chat sources. Wiring is many-to-many, so a surface
// serving both agents is the ordinary shape — and the claim is what puts each
// agent in the list an unaddressed message is answered with.
func TestHaBothRoutesClaimTheChatSources(t *testing.T) {
	out := helmTemplate(t, haArgs(
		"--set", "home-assistant.wiringEnabled=true",
		"--set", "home-assistant.pipelines.chatSources={console-ha,home-ops}",
	)...)

	control := stripComments(haDoc(t, out, "Pipeline", "ha-control"))
	ops := stripComments(haDoc(t, out, "Pipeline", "ha-ops"))
	for _, doc := range []string{control, ops} {
		for _, src := range []string{"- name: console-ha", "- name: home-ops"} {
			if !strings.Contains(doc, src) {
				t.Fatalf("both routes claim every chat source, missing %q:\n%s", src, doc)
			}
		}
	}
	// The log source is the ONLY asymmetry between them.
	if !strings.Contains(ops, "- name: ha-logs") {
		t.Fatalf("the ops route must claim the log source:\n%s", ops)
	}
	if strings.Contains(control, "- name: ha-logs") {
		t.Fatalf("the control route answers people, not the log:\n%s", control)
	}

	// The split is USE versus FIX, so BOTH bind the service-call toolset. What
	// separates them is the REST path: configuration is what the ops agent
	// repairs, and no Assist intent reaches configuration.
	for _, doc := range []string{control, ops} {
		if !strings.Contains(doc, "- name: ha-actions") {
			t.Fatalf("both routes bind the service-call toolset:\n%s", doc)
		}
	}
	if !strings.Contains(ops, "- name: agentops-shell") {
		t.Fatalf("the ops route must bind the shell toolset — REST is how it reconfigures:\n%s", ops)
	}
	if strings.Contains(control, "- name: agentops-shell") {
		t.Fatalf("the control route must NOT bind a shell: it works through the intents:\n%s", control)
	}
}

// The OPERATOR credential gates the fixing half. With none, a house that can be
// used but not repaired is a configuration rather than a half-install: no ops
// profile and no ops route.
func TestHaWithoutOperatorCredentialShipsNoFixingLane(t *testing.T) {
	out := helmTemplate(t,
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlSecret=ha-control",
		"--set", "home-assistant.wiringEnabled=true")
	for _, doc := range splitDocs(out) {
		if !strings.Contains(doc, "agentops-home-assistant") {
			continue
		}
		if strings.Contains(doc, "\nkind: AgentProfile\n") && strings.Contains(doc, "name: ha-operator") {
			t.Fatal("no operator credential must render no operator profile")
		}
		if strings.Contains(doc, "\nkind: Pipeline\n") && strings.Contains(doc, "name: ha-ops") {
			t.Fatal("no operator credential must render no fixing route")
		}
	}
	haDoc(t, out, "Pipeline", "ha-control")
}

// A credential supplied as a TOKEN makes the bundle create the Secret, deriving
// BOTH keys from one value — which is what lets a secret manager hand this chart
// a reference instead of anyone creating a Secret by hand.
func TestHaTokenFormCreatesTheSecret(t *testing.T) {
	out := helmTemplate(t,
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlToken=CTOK",
		"--set", "home-assistant.homeAssistant.credentials.operatorToken=OTOK")
	for _, tc := range []struct{ name, token string }{
		{"agentops-ha-control", "CTOK"},
		{"agentops-ha-operator", "OTOK"},
	} {
		doc := haDoc(t, out, "Secret", tc.name)
		if !strings.Contains(doc, "token: "+strconv.Quote(tc.token)) {
			t.Errorf("%s must carry the raw token:\n%s", tc.name, doc)
		}
		// The header value is substituted WHOLE, so the scheme lives inside the
		// Secret rather than in front of it.
		if !strings.Contains(doc, "authorization: "+strconv.Quote("Bearer "+tc.token)) {
			t.Errorf("%s must derive the complete header value:\n%s", tc.name, doc)
		}
	}
	// The MCP path authenticates as CONTROL: every Assist intent is within that
	// user's rights, so defaulting to the operator would widen the shared path
	// and buy no capability.
	cfg := haDoc(t, out, "MCPConfig", "ha-api")
	if !strings.Contains(cfg, "name: agentops-ha-control") {
		t.Fatalf("the MCP path must authenticate as the control user:\n%s", cfg)
	}
}

// Two sources for one token is ambiguous, so it fails the render rather than
// picking one.
func TestHaBothCredentialFormsIsRefused(t *testing.T) {
	msg := helmTemplateErr(t,
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlSecret=ha-control",
		"--set", "home-assistant.homeAssistant.credentials.controlToken=CTOK")
	if !strings.Contains(msg, "not both") {
		t.Fatalf("expected the ambiguity to be refused, got:\n%s", msg)
	}
}

// The MCP server key is FIXED. It IS the mcp__homeassistant__* namespace named
// in every allowlist, so a values path here would let a rename silently strip an
// agent's tools instead of failing.
func TestHaMCPServerKeyIsFixed(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	cfg := stripComments(haDoc(t, out, "MCPConfig", "ha-api"))
	if !strings.Contains(cfg, "\n    homeassistant:\n") {
		t.Fatalf("the MCP server key must be homeassistant:\n%s", cfg)
	}
	if !strings.Contains(cfg, "type: http") || !strings.Contains(cfg, "/api/mcp") {
		t.Fatalf("an empty url must default onto Home Assistant's streamable HTTP endpoint:\n%s", cfg)
	}
	if strings.Contains(cfg, "/mcp_server/sse") {
		t.Fatalf("the default must not be the legacy SSE endpoint, which a POST gets a 405 from:\n%s", cfg)
	}
}

// The legacy transport stays reachable for a runtime that speaks it, and keeps
// its own path.
func TestHaMCPLegacySSEIsStillSelectable(t *testing.T) {
	out := helmTemplate(t, append(haArgs(), "--set", "home-assistant.mcp.transport=sse")...)
	cfg := stripComments(haDoc(t, out, "MCPConfig", "ha-api"))
	if !strings.Contains(cfg, "type: sse") || !strings.Contains(cfg, "/mcp_server/sse") {
		t.Fatalf("transport=sse must select the legacy endpoint:\n%s", cfg)
	}
}

// Tools are ENUMERATED, never wildcarded. A server-wide wildcard spans both
// halves of the risk split and defeats it — which is exactly what the split
// replaces.
func TestHaToolsetsAreEnumerated(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	for _, name := range []string{"ha-observability", "ha-actions"} {
		doc := stripComments(haDoc(t, out, "MCPToolset", name))
		if strings.Contains(doc, "*") {
			t.Fatalf("toolset %s must enumerate its tools, found a wildcard:\n%s", name, doc)
		}
		if !strings.Contains(doc, "mcp__homeassistant__") {
			t.Fatalf("toolset %s names no Home Assistant tools:\n%s", name, doc)
		}
	}
}

// The default rule set's SHAPE, pinned for the same reasons as the cluster
// events one: the tuning stays editable, the two properties that make it safe do
// not.
func TestHaDefaultRulesShape(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	src := stripComments(haDoc(t, out, "SignalSource", "ha-logs"))

	blocks := haRuleBlocks(src)
	if len(blocks) == 0 {
		t.Fatal("no default rules rendered")
	}
	assertHaPastTenseConditionsNeverDwell(t, blocks)
	assertHaLastRuleIsUndwelledCatchAll(t, blocks)
	assertHaCarriesExplicitZeroCooldownNoGroupingOrWindow(t, src)
}

// assertHaPastTenseConditionsNeverDwell: anything describing something that
// ALREADY happened must never dwell — a re-check would find the recovered
// house and erase the incident.
func assertHaPastTenseConditionsNeverDwell(t *testing.T, blocks []string) {
	t.Helper()
	for _, pastTense := range []string{"Error executing script", `level="CRITICAL"`} {
		line := blockContaining(blocks, pastTense)
		if line == "" {
			t.Errorf("past-tense condition %q is not covered by any rule", pastTense)
			continue
		}
		if !strings.Contains(line, `for: "0"`) {
			t.Errorf("past-tense condition %q must carry for: \"0\", got rule:\n%s", pastTense, line)
		}
	}
}

// blockContaining returns the first block containing needle, or "".
func blockContaining(blocks []string, needle string) string {
	for _, b := range blocks {
		if strings.Contains(b, needle) {
			return b
		}
	}
	return ""
}

func assertHaLastRuleIsUndwelledCatchAll(t *testing.T, blocks []string) {
	t.Helper()
	last := blocks[len(blocks)-1]
	if !strings.Contains(last, "matchers: []") {
		t.Fatalf("the last rule must be a catch-all:\n%s", last)
	}
	if strings.Contains(last, "action: drop") {
		t.Fatalf("the catch-all must never be a drop:\n%s", last)
	}
	if !strings.Contains(last, "for:") {
		t.Fatalf("the catch-all must carry a dwell:\n%s", last)
	}
}

// assertHaCarriesExplicitZeroCooldownNoGroupingOrWindow: grouping by
// integration is adapter-side now (minted in the existing pending/dwell
// logic, keyed on condition identity), never a chart-rendered value — one
// broken hub logs from several code paths and is one conversation.
// cooldownHours is pinned explicit at 0 because that dwell logic is already
// the cooldown window; this adapter implements no time axis either, so a
// window key would be one it silently never honors rather than one it
// rejects.
func assertHaCarriesExplicitZeroCooldownNoGroupingOrWindow(t *testing.T, src string) {
	t.Helper()
	if !strings.Contains(src, "cooldownHours: 0") {
		t.Fatalf("the log source must pin cooldownHours to 0:\n%s", src)
	}
	for _, retired := range []string{"grouping:", "signatureLabels", "windowDays"} {
		if strings.Contains(src, retired) {
			t.Fatalf("the log source must carry no %s, grouping is adapter-side now:\n%s", retired, src)
		}
	}
	for _, absent := range []string{"timeIntervals", "muteTimeIntervals"} {
		if strings.Contains(src, absent) {
			t.Errorf("the log source must declare no %s:\n%s", absent, src)
		}
	}
}

// The REST path is per ROUTE, and an explicit value still moves both. Its
// default asymmetry is the design: configuration is what the ops agent repairs,
// and no Assist intent reaches configuration.
func TestHaRestAccessIsPerRoute(t *testing.T) {
	shell := "- name: agentops-shell"

	derived := helmTemplate(t, haArgs("--set", "home-assistant.wiringEnabled=true")...)
	if !strings.Contains(stripComments(haDoc(t, derived, "Pipeline", "ha-ops")), shell) {
		t.Error("the ops route needs the REST path to reconfigure anything")
	}
	if strings.Contains(stripComments(haDoc(t, derived, "Pipeline", "ha-control")), shell) {
		t.Error("the everyday route must not get its token's whole surface by default")
	}

	off := helmTemplate(t, haArgs(
		"--set", "home-assistant.wiringEnabled=true",
		"--set", "home-assistant.pipelines.restAccess=false")...)
	if strings.Contains(stripComments(haDoc(t, off, "Pipeline", "ha-ops")), shell) {
		t.Error("an explicit false must take the REST path away from the ops route too")
	}
}

// Profiles carry identity ONLY. allowedTools and mcp were deleted from this CRD
// once already, and re-adding them here is the mistake to catch at render time.
func TestHaProfilesCarryNoCapabilities(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	for _, name := range []string{"ha-user", "ha-operator"} {
		doc := stripComments(haDoc(t, out, "AgentProfile", name))
		for _, forbidden := range []string{"allowedTools", "mcpConfigs", "toolsets"} {
			if strings.Contains(doc, forbidden) {
				t.Errorf("profile %s must carry no capabilities, found %q:\n%s", name, forbidden, doc)
			}
		}
		if !strings.Contains(doc, "HA_URL") {
			t.Errorf("profile %s must carry its connectivity env:\n%s", name, doc)
		}
	}
}

// The adapter's data source is the house, not the cluster, so it names no
// account and inherits the floor — an identity denied every verb. Naming one
// would be claiming a grant it has no use for.
func TestHaAdapterNamesNoIdentity(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	doc := stripComments(haDoc(t, out, "SignalAdapter", "home-assistant"))
	if strings.Contains(doc, "serviceAccountName:") {
		t.Fatalf("the ha adapter reaches no Kubernetes API and must name no account:\n%s", doc)
	}
	if !strings.Contains(doc, "singleton: true") {
		t.Fatalf("two sessions would post every record twice:\n%s", doc)
	}
	// credentialKeys entries key on `key`. Spelling it `name` renders, passes
	// every template assertion, and is REJECTED by the API server on apply —
	// which is how it was found.
	if !strings.Contains(doc, "- key: token") {
		t.Fatalf("credentialKeys entries must use `key`, not `name`:\n%s", doc)
	}
}

// haRuleBlocks splits the rendered `rules:` list into its entries.
func haRuleBlocks(src string) []string {
	_, after, ok := strings.Cut(src, "\n    rules:\n")
	if !ok {
		return nil
	}
	body, _, _ := strings.Cut(after, "\n    route:")
	var out []string
	for _, chunk := range strings.Split(body, "\n    - ") {
		if strings.TrimSpace(chunk) != "" {
			out = append(out, chunk)
		}
	}
	return out
}

// The ADMIN MCP path exists because Home Assistant's built-in server exposes
// Assist intents only: it cannot read a log, reload an integration, or disable
// an entity. Those live in registries served over the WebSocket API, and an ops
// agent without this component hands the job back.
func TestHaAdminMcpIsOffByDefault(t *testing.T) {
	out := helmTemplate(t, haArgs("--set", "home-assistant.wiringEnabled=true")...)
	for _, absent := range []string{"ha-admin-api", "agentops-mcp-ha"} {
		if strings.Contains(out, absent) {
			t.Fatalf("the admin MCP path is opt-in, found %q", absent)
		}
	}
}

// Two servers, split by lane. The control route reaches ONE server that cannot
// touch configuration, so the split is a wall rather than an allowlist.
func TestHaAdminMcpIsBoundToTheOpsRouteOnly(t *testing.T) {
	out := helmTemplate(t, haArgs(
		"--set", "home-assistant.wiringEnabled=true",
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcpServer.enabled=true")...)

	control := stripComments(haDoc(t, out, "Pipeline", "ha-control"))
	ops := stripComments(haDoc(t, out, "Pipeline", "ha-ops"))
	for _, admin := range []string{"ha-admin-api", "- name: ha-admin"} {
		if strings.Contains(control, admin) {
			t.Fatalf("the control route must not reach the admin server, found %q:\n%s", admin, control)
		}
		if !strings.Contains(ops, admin) {
			t.Fatalf("the ops route must bind %q:\n%s", admin, ops)
		}
	}

	// Distinct server keys: two servers with two tool vocabularies, so one key
	// for both would make an allowlist entry mean whichever happened to bind.
	cfg := stripComments(haDoc(t, out, "MCPConfig", "ha-admin-api"))
	if !strings.Contains(cfg, "\n    homeassistant_admin:\n") {
		t.Fatalf("the admin server key must be homeassistant_admin:\n%s", cfg)
	}
}

// The tools are enumerated from the server's real list. A wildcard would grant
// restarting Home Assistant, deleting registry objects and installing HACS
// packages in one line.
func TestHaAdminToolsetIsEnumeratedAndWithholdsTheDestructive(t *testing.T) {
	out := helmTemplate(t, haArgs(
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcpServer.enabled=true")...)
	doc := stripComments(haDoc(t, out, "MCPToolset", "ha-admin"))

	if strings.Contains(doc, "*") {
		t.Fatalf("the admin toolset must enumerate:\n%s", doc)
	}
	// The tools that answer the failures this component exists for, including
	// registry removal — a stale entity or device is cheap to recreate, and
	// the operator's prompt is the gate on it.
	for _, want := range []string{"ha_set_entity", "ha_set_integration", "ha_get_logs", "ha_reload_core", "ha_remove_entity", "ha_remove_device"} {
		if !strings.Contains(doc, "mcp__homeassistant_admin__"+want) {
			t.Errorf("the admin toolset must grant %s — it is why this component exists", want)
		}
	}
	// Withheld by default, one per class: restart and backups, software and
	// preferences, and deletes of what a person WROTE. Adding one is a values
	// decision.
	for _, absent := range []string{"ha_restart", "ha_manage_backup", "ha_manage_hacs", "ha_config_remove_automation"} {
		if strings.Contains(doc, "mcp__homeassistant_admin__"+absent) {
			t.Errorf("%s must not ship in the default allowlist", absent)
		}
	}
}

// The operator's describe-and-stop rule states a CONFIRMATION GATE, not a
// permanent refusal: a person's reply in the thread authorizes the described
// action.
func TestHaOperatorPromptStatesAConfirmationGate(t *testing.T) {
	out := helmTemplate(t, haArgs()...)
	doc := haDoc(t, out, "AgentProfile", "ha-operator")
	if !strings.Contains(doc, "confirming it") || !strings.Contains(doc, "is that authorization") {
		t.Fatalf("the operator prompt must state that a reply in the thread is the authorization:\n%s", doc)
	}
	if !strings.Contains(doc, "never ask twice") || !strings.Contains(doc, "Never read a later message as authorization") {
		t.Fatalf("the operator prompt must forbid asking again and reading a later message as authorization:\n%s", doc)
	}
}

// Either the bundle deploys a server or it points at one. Enabled with neither
// renders an MCPConfig aimed at nothing, which costs the agent its tools and
// looks installed — so it fails instead.
func TestHaAdminMcpNeedsAServer(t *testing.T) {
	msg := helmTemplateErr(t, haArgs("--set", "home-assistant.adminMcp.enabled=true")...)
	if !strings.Contains(msg, "no server to reach") {
		t.Fatalf("expected the missing-server guard, got:\n%s", msg)
	}
}

// Pointing at a server you already run — a HACS MCP integration inside Home
// Assistant, say — renders the CRs and no workload.
func TestHaAdminMcpCanUseAnExistingServer(t *testing.T) {
	out := helmTemplate(t, haArgs(
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcp.url=https://ha.example.org/api/mcp")...)
	cfg := stripComments(haDoc(t, out, "MCPConfig", "ha-admin-api"))
	if !strings.Contains(cfg, "https://ha.example.org/api/mcp") {
		t.Fatalf("the configured url must win:\n%s", cfg)
	}
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "\nkind: Deployment\n") && strings.Contains(doc, "agentops-mcp-ha") {
			t.Fatal("pointing at an existing server must render no workload")
		}
	}
}

// The server holds a credential that can change the whole house, so it runs
// under its OWN identity — the same two-wall argument kubernetes's server makes.
func TestHaAdminMcpServerHasItsOwnIdentity(t *testing.T) {
	out := helmTemplate(t, haArgs(
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcpServer.enabled=true")...)
	dep := haDoc(t, out, "Deployment", "agentops-mcp-ha")
	// IT RENDERS NO ACCOUNT AND NAMES NONE. This server talks to Home Assistant
	// over HTTP and mounts no token, so the identity it runs as is never
	// presented to the API server — an account here would be a name, not a
	// wall. Its two walls are the Home Assistant TOKEN and the bound toolset.
	if strings.Contains(dep, "serviceAccountName:") {
		t.Fatalf("a pod that mounts no token gains nothing from naming an account:\n%s", dep)
	}
	if !strings.Contains(dep, "automountServiceAccountToken: false") {
		t.Fatalf("the server must mount no token:\n%s", dep)
	}
	for _, doc := range strings.Split(out, "\n---") {
		if strings.Contains(doc, "\nkind: ServiceAccount\n") && strings.Contains(doc, "agentops-mcp-ha") {
			t.Fatalf("no account is rendered for a workload that never authenticates:\n%s", doc)
		}
	}
	// Env var NAMES are read off the image, not its documentation — the docs
	// describe the Home Assistant ADD-ON, a different deployment.
	for _, env := range []string{"HOMEASSISTANT_URL", "HOMEASSISTANT_TOKEN", "MCP_PORT", "MCP_SECRET_PATH"} {
		if !strings.Contains(dep, "name: "+env) {
			t.Errorf("the server needs %s", env)
		}
	}
	if !strings.Contains(dep, `command: ["ha-mcp-web"]`) {
		t.Errorf("ha-mcp-web is the env-driven HTTP entry point:\n%s", dep)
	}

	msg := helmTemplateErr(t, haArgs(
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcpServer.enabled=true",
		"--set", "home-assistant.adminMcpServer.serviceAccountName=shared",
		"--set", "global.agentops.runtimeDefaults.serviceAccountName=shared")...)
	if !strings.Contains(msg, "must NOT be the runtime") {
		t.Fatalf("sharing the runtime identity collapses the two walls, got:\n%s", msg)
	}
}

// EVERY CHART-SHIPPED PROFILE DECLARES ITS OUTPUT CONTRACT.
//
// The field is REQUIRED on the CR with no default, so a template that forgets
// it renders a profile the API refuses. That failure is at apply time, on an
// install, which is exactly where a render test is cheaper.
func TestEveryShippedProfileDeclaresItsOutputFormat(t *testing.T) {
	out := helmTemplate(t,
		"--set", "kubernetes.enabled=true",
		"--set", "prometheus.enabled=true",
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.operatorToken=t",
	)
	profiles := []string{"k8s-engineer", "alert-investigator", "ha-user", "ha-operator"}
	for _, name := range profiles {
		if !strings.Contains(out, "name: "+name) {
			t.Fatalf("%s is not in the render — this test would pass vacuously", name)
		}
	}
	// One declaration per profile, and all of them `blocks`: the shipped agents
	// are written against the shared specification.
	if got := strings.Count(out, "outputFormat: blocks"); got != len(profiles) {
		t.Errorf("got %d outputFormat declarations, want %d", got, len(profiles))
	}
}

// An install may decline it per profile, which is what `none` is for.
func TestOutputFormatCanBeDeclined(t *testing.T) {
	out := helmTemplate(t,
		"--set", "kubernetes.enabled=true",
		"--set", "kubernetes.profile.outputFormat=none",
	)
	if !strings.Contains(out, "outputFormat: none") {
		t.Fatal("an install must be able to decline the shared format")
	}
}

// THE POSTURE PARAGRAPH IS THE THIRD WALL ON allowPodExecution.
//
// The route account's rules and the MCP server's role are gated by one value,
// and neither is visible from the agent's tool list: the server advertises the
// workload-patch tool whatever the gate says, and the API server refuses it one
// hop later. On the reference install the acting route was asked to add a
// nodeSelector to a Deployment, tried the patch, and reported an RBAC fault
// where the install had made a decision. So the kubernetes bundle's profile is
// TOLD, from the same value — one profile, never a second one per posture,
// because a profile picked by hand to match a value drifts the first time it
// is flipped. These pin the three states the spec names.

// everyBundleCoordinator renders the chart-rendered Coordinator with EVERY
// shipped route in its agents[]: both kubernetes routes, prometheus's one, and
// both home-assistant routes, plus the reaper the template folds in itself.
func everyBundleCoordinator(t *testing.T, args ...string) string {
	t.Helper()
	return helmTemplate(t, append([]string{
		"--set", "global.agentops.wiringMode=coordinator",
		"--set", "reaper.enabled=true",
		"--set", "kubernetes.enabled=true",
		"--set", "kubernetes.wiringEnabled=true",
		"--set", "kubernetes.pipelines.observe.enabled=true",
		"--set", "kubernetes.pipelines.admin.enabled=true",
		"--set", "prometheus.enabled=true",
		"--set", "prometheus.wiringEnabled=true",
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlToken=CTOK",
		"--set", "home-assistant.homeAssistant.credentials.operatorToken=OTOK",
		"--set", "home-assistant.wiringEnabled=true",
	}, args...)...)
}

// coordinatorRole returns the coordinating agent's rendered systemPrompt body,
// de-indented, the same way k8sEngineerRole does for the bundle profile.
func coordinatorRole(t *testing.T, args ...string) string {
	t.Helper()
	out := everyBundleCoordinator(t, args...)
	doc := findDocByKindAndName(t, out, "AgentProfile", "agentops-coordinator")
	_, after, ok := strings.Cut(doc, "systemPrompt: |\n")
	if !ok {
		t.Fatalf("the coordinator profile renders no systemPrompt:\n%s", doc)
	}
	body, _, _ := strings.Cut(after, "\n  outputFormat:")
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(strings.TrimRight(line, " "), "    ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// coordinatorAgentDescriptions reads name → description off the rendered
// Coordinator's agents[] — the exact text list_agents hands the coordinating
// agent, since the manager returns spec.agents as stored.
func coordinatorAgentDescriptions(t *testing.T, rendered string) map[string]string {
	t.Helper()
	doc := findDocByKindAndName(t, rendered, "Coordinator", "agentops-coordinator")
	_, agents, ok := strings.Cut(doc, "\n  agents:\n")
	if !ok {
		t.Fatalf("the Coordinator renders no agents[]:\n%s", doc)
	}
	out := map[string]string{}
	name := ""
	for _, line := range strings.Split(agents, "\n") {
		switch {
		case strings.HasPrefix(line, "    - name: "):
			name = strings.TrimPrefix(line, "    - name: ")
		case strings.HasPrefix(line, "      description: "):
			quoted := strings.TrimPrefix(line, "      description: ")
			text, err := strconv.Unquote(quoted)
			if err != nil {
				t.Fatalf("agents[%s].description is not a quoted scalar: %v\n%s", name, err, line)
			}
			out[name] = text
		}
	}
	return out
}

// THE COORDINATING AGENT IS AN ORCHESTRATOR, AND THE PROMPT SAYS SO.
//
// It used to be a dispatcher — "your only job is reading what started the
// conversation and routing it", "pick the one whose description matches what
// arrived". A lookup with no hit returns nothing: asked directly to restart a
// pod on the reference install, it answered that it had no tools while
// k8s-operate sat in agents[]. This pins the sentences that make it delegate
// instead, and the ordering the operator's prefix and the self-heal paragraph
// have always had around them.
//
// A second live regression shaped the rest: a conversation that had delegated
// correctly drifted, within the SAME conversation, into inventorying its own
// toolbox and answering "this can't be answered live" from it. The prompt
// also claimed "you hold no domain tool yourself" while the runtime visibly
// handed it a shell — a prompt contradicting the observed toolbox gets
// discounted wholesale. Hence the pins on the mandatory first call, the
// re-scoped generic tools, the verdict rule and the loop-never-expires line.
func TestCoordinatorPromptIsAnOrchestratorRole(t *testing.T) {
	role := coordinatorRole(t)
	for _, phrase := range []string{
		"an orchestrator, not a",
		"YOUR TOOLS ARE THE AGENTS",
		"never answer that you have no tools",
		"say which kind of agent",
		"this install does not list",
		"1. Analyse.",
		"2. Delegate.",
		"3. Decide.",
		"`list_agents`",
		"`invoke`",
		"`escalate`",
		"A person's direct instruction to act",
		"IS the authorisation",
		"Do not ask the person to confirm",
		"A change YOU conclude is worth making",
		"is proposed, not made",
		"An observing agent running out of evidence is not a dead end",
		"same task to that domain's acting counterpart",
		"needs no approval",
		"AND THE FIRST TOOL CALL OF EVERY CONVERSATION",
		"that roster's fact",
		"is not among your tools",
		"your coordination path is broken",
		"housekeeping around delegation",
		"IS the signal to invoke the agent",
		"This loop never expires",
		"never your own recent attempts",
		"Your own lack of access is never evidence",
		"the answer is premature",
	} {
		if !strings.Contains(role, phrase) {
			t.Errorf("the coordinating agent's role lacks %q:\n%s", phrase, role)
		}
	}
	// The dispatcher's sentences are gone, not merely outnumbered — and so is
	// the toolbox claim the agent could see was false.
	for _, retired := range []string{
		"only job is reading what started the conversation and routing it",
		"Pick the one whose description matches",
		"description of when to use it",
		"You hold no domain tool yourself",
	} {
		if strings.Contains(role, retired) {
			t.Errorf("the role still carries the dispatcher sentence %q:\n%s", retired, role)
		}
	}
	// The self-heal paragraph (coordinator-self-heal) still closes the role and
	// still names the reaper entry and its source — the one entry the prompt
	// names, because it is chosen by trigger.
	// findDocByKindAndName strips every `#`-led line, the markdown heading
	// included, so the paragraph is anchored on its first sentence.
	at := strings.LastIndex(role, "One of your claimed sources")
	if at < 0 {
		t.Fatalf("the self-heal paragraph is gone from the role:\n%s", role)
	}
	tail := role[at:]
	if !strings.Contains(tail, "`reaper-sweep`") || !strings.Contains(tail, "invoke the entry named `reaper`") {
		t.Errorf("the self-heal paragraph must still close the role naming the reaper and its source:\n%s", tail)
	}
	if !strings.HasPrefix(role, "You are the coordinating agent") {
		t.Errorf("with no prefix the role opens with the orchestrator sentence:\n%s", role)
	}
}

func TestCoordinatorPromptKeepsTheOperatorsPrefixFirst(t *testing.T) {
	role := coordinatorRole(t, "--set", "coordinator.systemPromptPrefix=Severity P1 means a person is paged.")
	if !strings.HasPrefix(role, "Severity P1 means a person is paged.\n\nYou are the coordinating agent") {
		t.Errorf("the operator's prefix must lead the generated role after one blank line:\n%s", role)
	}
}

// EVERY SHIPPED DESCRIPTION STATES PURPOSE AND REACH, NOT A TRIGGER.
//
// The description is the whole of what the coordinating agent knows about an
// entry (coordinator-model). Written as a trigger — "a cluster event", "once
// the cause is known", "a firing alert" — it matches an arriving signal and
// nothing a person types, so a direct instruction found no entry at all. Each
// now says what the agent IS, what it CAN do in the actions its toolset
// supports, what it CANNOT, and what to hand it. The reaper is the stated
// exception: for it the trigger is the purpose.
func TestCoordinatorDescriptionsStatePurposeNotTrigger(t *testing.T) {
	descs := coordinatorAgentDescriptions(t, everyBundleCoordinator(t))
	// Prometheus's entry is named for the PROFILE (alert-investigator), not the
	// route (alert-triage) — gotchas.md's bundle table says so.
	for _, name := range []string{"k8s-observe", "k8s-operate", "alert-investigator", "ha-control", "ha-ops", "reaper"} {
		if descs[name] == "" {
			t.Errorf("agents[] lacks %q with every bundle enabled; got %v", name, descs)
		}
	}
	retiredOpenings := []string{
		"Investigate a Kubernetes cluster event",
		"Act on the cluster to remediate",
		"Investigate a firing alert",
		"Answer an everyday question",
		"Repair or reconfigure a Home Assistant integration once",
	}
	// What each domain entry must say it CAN do, in the words of its own
	// toolset, and what it CANNOT — one of each, so a rewrite that drops either
	// half fails here.
	must := map[string][]string{
		"k8s-observe":        {"read-only", "logs", "Cannot change anything", "Hand it"},
		"k8s-operate":        {"act on the cluster", "restart a workload by deleting its pod", "scale", "patch", "pod execution", "Cannot touch kube-system", "Hand it an instruction"},
		"alert-investigator": {"PromQL", "Cannot change anything", "Hand it a firing alert"},
		"ha-control":         {"Assist intents", "operate the house", "Cannot reach configuration", "Hand it"},
		"ha-ops":             {"REST API", "diagnose", "reaches configuration", "Describes and stops", "Hand it"},
	}
	// The CRD caps a description (coordinator_types.go, MaxLength) and helm
	// template validates no schema, so the first live install of the
	// purpose-shaped texts failed at the API server on two of them under the
	// old 512-byte cap. Bytes, not runes: an em dash is three.
	assertDescriptionsUnderCap(t, descs, 2048)
	for name, phrases := range must {
		assertPurposeDescription(t, name, descs[name], retiredOpenings, phrases)
	}
	// ha-control USES the house (profiles.user.systemPrompt) — it was described
	// as read-only, which was simply false.
	if strings.Contains(descs["ha-control"], "read-only") {
		t.Errorf("ha-control acts on the house and must not be called read-only:\n%s", descs["ha-control"])
	}
	// The reaper keeps its instruction-shaped description, naming its source.
	if !strings.Contains(descs["reaper"], "ONLY in response to the self-heal signal from source \"reaper-sweep\"") {
		t.Errorf("the reaper's description must stay trigger-shaped and name its source:\n%s", descs["reaper"])
	}
}

// assertPurposeDescription checks one entry's description states a purpose:
// no retired trigger opening, every required phrase, no moment-gating.
func assertPurposeDescription(t *testing.T, name, d string, retiredOpenings, phrases []string) {
	t.Helper()
	for _, opening := range retiredOpenings {
		if strings.HasPrefix(d, opening) {
			t.Errorf("%s's description is the retired trigger %q again:\n%s", name, opening, d)
		}
	}
	for _, phrase := range phrases {
		if !strings.Contains(d, phrase) {
			t.Errorf("%s's description lacks %q:\n%s", name, phrase, d)
		}
	}
	if strings.Contains(d, "once the cause is known") {
		t.Errorf("%s's description still gates itself on a moment rather than stating a purpose:\n%s", name, d)
	}
}

// assertDescriptionsUnderCap fails for every description over the byte cap.
func assertDescriptionsUnderCap(t *testing.T, descs map[string]string, limit int) {
	t.Helper()
	for name, d := range descs {
		if len(d) > limit {
			t.Errorf("%s's description is %d bytes, over the CRD's %d:\n%s", name, len(d), limit, d)
		}
	}
}

// ---- coordinator.agents override (coordinator-agents-override) -----------

// Empty coordinator.agents (today's default) must not change the derived
// roster at all — a bundle install upgrading the chart gets byte-identical
// output.
func TestCoordinatorAgentsOverrideEmptyIsByteIdentical(t *testing.T) {
	before := findDocByKindAndName(t, everyBundleCoordinator(t), "Coordinator", "agentops-coordinator")
	after := findDocByKindAndName(t, everyBundleCoordinator(t, "--set", "coordinator.agents=null"), "Coordinator", "agentops-coordinator")
	if before != after {
		t.Fatalf("an unset coordinator.agents must not change the rendered Coordinator:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// A set coordinator.agents REPLACES the contributions-derived roster
// outright (design.md - Decisions, "Replace, never merge") and maps
// `capability` to capabilityRef, `coordinator` to coordinatorRef.
func TestCoordinatorAgentsOverrideReplacesRoster(t *testing.T) {
	out := everyBundleCoordinator(t,
		"--set", "coordinator.agents[0].name=stated-capability",
		"--set", "coordinator.agents[0].description=a stated agent",
		"--set", "coordinator.agents[0].capability=some-capability",
		"--set", "coordinator.agents[1].name=stated-coordinator",
		"--set", "coordinator.agents[1].description=a nested coordinator",
		"--set", "coordinator.agents[1].coordinator=nested-coordinator",
	)
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if !strings.Contains(doc, "- name: stated-capability") || !strings.Contains(doc, "capabilityRef:\n        name: some-capability") {
		t.Errorf("the capability entry must map to capabilityRef:\n%s", doc)
	}
	if !strings.Contains(doc, "- name: stated-coordinator") || !strings.Contains(doc, "coordinatorRef:\n        name: nested-coordinator") {
		t.Errorf("the coordinator entry must map to coordinatorRef:\n%s", doc)
	}
	// None of the bundle-contributed entries survive — the override replaces,
	// it never merges.
	for _, retired := range []string{"k8s-observe", "k8s-operate", "alert-investigator", "ha-control", "ha-ops"} {
		if strings.Contains(doc, "- name: "+retired) {
			t.Errorf("coordinator.agents must replace the derived roster, found %q still rendered:\n%s", retired, doc)
		}
	}
}

// The reaper fold-in (coordinator-self-heal) still appends on top of a set
// override — the override point sits ABOVE the fold-in (design.md).
func TestCoordinatorAgentsOverrideKeepsReaperFoldIn(t *testing.T) {
	out := everyBundleCoordinator(t,
		"--set", "coordinator.agents[0].name=stated",
		"--set", "coordinator.agents[0].description=a stated agent",
		"--set", "coordinator.agents[0].capability=some-capability",
	)
	doc := findDocByKindAndName(t, out, "Coordinator", "agentops-coordinator")
	if !strings.Contains(doc, "- name: stated") {
		t.Errorf("the overridden entry must still render:\n%s", doc)
	}
	if !strings.Contains(doc, "- name: reaper") {
		t.Errorf("the reaper fold-in must still append on top of a set override:\n%s", doc)
	}
	if !strings.Contains(doc, "signalSourceRefs:") || !strings.Contains(doc, "- name: reaper-sweep") {
		t.Errorf("the reaper's signalSourceRefs claim must still fold in on top of a set override:\n%s", doc)
	}
}

// A malformed entry — both refs, or neither — fails the render naming the
// entry, mirroring coordinator-model's own "exactly one of" CEL rule rather
// than shipping a manifest the API server would reject.
func TestCoordinatorAgentsOverrideShapeGuard(t *testing.T) {
	neither := helmTemplateErr(t, "--set", "global.agentops.wiringMode=coordinator", "--set", "coordinator.agents[0].name=bad")
	if !strings.Contains(neither, "coordinator.agents[bad]") || !strings.Contains(neither, "neither capability nor coordinator") {
		t.Errorf("an entry with neither ref must fail naming it:\n%s", neither)
	}
	both := helmTemplateErr(t, "--set", "global.agentops.wiringMode=coordinator",
		"--set", "coordinator.agents[0].name=bad",
		"--set", "coordinator.agents[0].capability=a",
		"--set", "coordinator.agents[0].coordinator=b",
	)
	if !strings.Contains(both, "coordinator.agents[bad]") || !strings.Contains(both, "both capability and coordinator") {
		t.Errorf("an entry with both refs must fail naming it:\n%s", both)
	}
}

// k8sEngineerRole returns the rendered systemPrompt body of the bundle's
// profile, de-indented, with the outputFormat line that follows it cut off.
func k8sEngineerRole(t *testing.T, args ...string) string {
	t.Helper()
	out := helmTemplate(t, append([]string{"--set", "kubernetes.enabled=true"}, args...)...)
	doc := findDocByKindAndName(t, out, "AgentProfile", "k8s-engineer")
	_, after, ok := strings.Cut(doc, "systemPrompt: |\n")
	if !ok {
		t.Fatalf("k8s-engineer renders no systemPrompt:\n%s", doc)
	}
	body, _, _ := strings.Cut(after, "\n  outputFormat:")
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(strings.TrimRight(line, " "), "    ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

const postureMarker = "This install withholds pod execution"
const allowedPostureMarker = "This install allows pod execution"

// selfCloseMarker is coordinator-deployment-mode's self-close instruction
// (chart/templates/_helpers.tpl's `agentops.selfCloseInstruction`), appended
// to every bundle profile's prompt after everything else — including the
// posture paragraph, when both render.
const selfCloseMarker = "If a thread is bound to this conversation"

func TestK8sProfileStatesTheWithheldPosture(t *testing.T) {
	role := k8sEngineerRole(t)
	at := strings.Index(role, postureMarker)
	if at < 0 {
		t.Fatalf("with allowPodExecution off (the default) the role must state the posture:\n%s", role)
	}
	// LAST in the role: the shipped role precedes it, nothing follows it.
	if job := strings.Index(role, "You are a Kubernetes site reliability engineer"); job < 0 || job > at {
		t.Errorf("the posture paragraph must follow the shipped role, not replace or precede it:\n%s", role)
	}
	selfCloseAt := strings.Index(role, selfCloseMarker)
	if selfCloseAt < 0 {
		t.Fatalf("the self-close instruction must follow the posture paragraph:\n%s", role)
	}
	paragraph := role[at:selfCloseAt]
	if strings.Contains(strings.TrimRight(paragraph, "\n"), "\n\n") {
		t.Errorf("the posture paragraph must be the last thing before the self-close instruction:\n%s", paragraph)
	}
	// It names every workload kind runtimeWriteRules gates — widening the helper
	// without widening the text fails here.
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob"} {
		if !strings.Contains(paragraph, kind) {
			t.Errorf("the posture paragraph does not name %s, which the gate refuses to patch", kind)
		}
	}
	// ...and what the spec's scenario says it must say: the reason, what remains
	// possible, and the operator as the one to make the edit.
	for _, phrase := range []string{
		"Do not attempt",
		"where your tools allow",
		"suggest the operator makes the edit",
		"global.agentops.runtimeDefaults.allowPodExecution",
	} {
		if !strings.Contains(paragraph, phrase) {
			t.Errorf("the posture paragraph lacks %q:\n%s", phrase, paragraph)
		}
	}
}

func TestK8sProfilePostureFollowsTheGate(t *testing.T) {
	role := k8sEngineerRole(t, "--set", "global.agentops.runtimeDefaults.allowPodExecution=true")
	if strings.Contains(role, postureMarker) {
		t.Fatalf("with the gate on the RBAC grants the writes, so the role must not say they are withheld:\n%s", role)
	}
	if !strings.Contains(role, allowedPostureMarker) {
		t.Fatalf("with the gate on the role must say pod execution is available, not fall silent on it:\n%s", role)
	}
	if !strings.Contains(role, "You are a Kubernetes site reliability engineer") {
		t.Errorf("turning the gate on must leave the shipped role in place:\n%s", role)
	}
}

func TestK8sProfilePostureSurvivesAnOperatorsOwnRole(t *testing.T) {
	role := k8sEngineerRole(t, "--set", "kubernetes.profile.systemPrompt=Custom role text.")
	if !strings.HasPrefix(role, "Custom role text.") {
		t.Fatalf("the operator's role must come first:\n%s", role)
	}
	if !strings.Contains(role, "Custom role text.\n\n"+postureMarker) {
		t.Errorf("the posture paragraph must follow the operator's role after one blank line — the posture is the chart's fact, not the prompt author's:\n%s", role)
	}
}

// Emptying the value is how an install declines the paragraph, and the role
// then renders exactly as it did before the value existed.
func TestK8sProfilePostureCanBeDeclined(t *testing.T) {
	role := k8sEngineerRole(t, "--set", "kubernetes.profile.podExecutionWithheldPrompt=")
	if strings.Contains(role, postureMarker) {
		t.Fatalf("an emptied value must render no posture paragraph:\n%s", role)
	}
	// The self-close instruction (coordinator-deployment-mode) always follows
	// the shipped role now — declining the posture paragraph leaves the role
	// itself untouched, right up to that addition.
	before, _, ok := strings.Cut(role, "\n\n"+selfCloseMarker)
	if !ok {
		t.Fatalf("the self-close instruction must follow the shipped role:\n%s", role)
	}
	if !strings.HasSuffix(before, "Lead with the finding, then the evidence.") {
		t.Errorf("declining the paragraph must leave the shipped role exactly as it was:\n%s", before)
	}
}

// THE OTHER SIDE OF THE SAME WALL: an agent must be told what it gained, not
// just left to infer it from a tool appearing in its allowlist.
func TestK8sProfileStatesTheAllowedPosture(t *testing.T) {
	role := k8sEngineerRole(t, "--set", "global.agentops.runtimeDefaults.allowPodExecution=true")
	at := strings.Index(role, allowedPostureMarker)
	if at < 0 {
		t.Fatalf("with allowPodExecution on the role must state the posture:\n%s", role)
	}
	if job := strings.Index(role, "You are a Kubernetes site reliability engineer"); job < 0 || job > at {
		t.Errorf("the posture paragraph must follow the shipped role, not replace or precede it:\n%s", role)
	}
	selfCloseAt := strings.Index(role, selfCloseMarker)
	if selfCloseAt < 0 {
		t.Fatalf("the self-close instruction must follow the posture paragraph:\n%s", role)
	}
	paragraph := role[at:selfCloseAt]
	if strings.Contains(strings.TrimRight(paragraph, "\n"), "\n\n") {
		t.Errorf("the posture paragraph must be the last thing before the self-close instruction:\n%s", paragraph)
	}
	for _, phrase := range []string{
		"pods_exec",
		"has no dedicated API or MCP",
		"granted you for exactly this case",
		"global.agentops.runtimeDefaults.allowPodExecution",
	} {
		if !strings.Contains(paragraph, phrase) {
			t.Errorf("the posture paragraph lacks %q:\n%s", phrase, paragraph)
		}
	}
}

// Emptying the value is how an install declines the paragraph on the allowed
// side too, and the role then renders exactly as it did before the value
// existed.
func TestK8sProfileAllowedPostureCanBeDeclined(t *testing.T) {
	role := k8sEngineerRole(t, "--set", "global.agentops.runtimeDefaults.allowPodExecution=true",
		"--set", "kubernetes.profile.podExecutionAllowedPrompt=")
	if strings.Contains(role, allowedPostureMarker) {
		t.Fatalf("an emptied value must render no posture paragraph:\n%s", role)
	}
	before, _, ok := strings.Cut(role, "\n\n"+selfCloseMarker)
	if !ok {
		t.Fatalf("the self-close instruction must follow the shipped role:\n%s", role)
	}
	if !strings.HasSuffix(before, "Lead with the finding, then the evidence.") {
		t.Errorf("declining the paragraph must leave the shipped role exactly as it was:\n%s", before)
	}
}

// RWX IS THE SHIPPED DEFAULT ON BOTH VOLUMES, AND NOTHING CHECKED IT.
//
// It is the mode a MULTI-NODE install needs: concurrent conversations mount one
// claim at the same time, and ReadWriteOnce binds a volume to ONE node, so the
// second conversation to schedule elsewhere fails to attach at the moment of
// concurrency — far from the setting that caused it.
//
// The reason this went unpinned is the reason it needed pinning: the local demo
// OVERRIDES both volumes to ReadWriteOnce, because k3s local-path offers
// nothing else. So the shipped default was exercised by no test and no install
// anyone ran, and a template edit could have quietly dropped it to RWO for
// everybody.
//
// This pins the DEFAULT. It cannot prove RWX attaches — only a multi-node
// cluster with an RWX provisioner does that.
func TestBothVolumesDefaultToReadWriteMany(t *testing.T) {
	out := helmTemplate(t, "--set", "persistence.workspace.enabled=true")

	for _, claim := range []string{"agentops-context", "agentops-workspace"} {
		doc := claimDoc(t, out, claim)
		if !strings.Contains(doc, "- ReadWriteMany") {
			t.Errorf("%s does not default to ReadWriteMany. Concurrent conversations mount one claim "+
				"at once, so ReadWriteOnce fails the SECOND one to land on another node:\n%s", claim, doc)
		}
		if strings.Contains(doc, "ReadWriteOnce") {
			t.Errorf("%s ships ReadWriteOnce by default:\n%s", claim, doc)
		}
	}
}

// ...and the single-node escape hatch stays available, because the spec makes it
// a SUPPORTED configuration rather than a downgrade: "a ReadWriteOnce claim...
// with runtime pods pinned to that node SHALL be a documented, supported way"
// to have durable context.
//
// What must never be silent is RWO with NOTHING PINNED, which is the shape that
// works until concurrency and then fails on attachment. The chart reports that
// in its notes — pinned elsewhere in this file.
func TestReadWriteOnceRemainsExpressible(t *testing.T) {
	doc := claimDoc(t, helmTemplate(t,
		"--set", "persistence.context.accessModes={ReadWriteOnce}"), "agentops-context")

	if !strings.Contains(doc, "- ReadWriteOnce") {
		t.Errorf("a single-node install must still be able to ask for ReadWriteOnce:\n%s", doc)
	}
}

// DEMO MODE ASKS FOR ReadWriteOnce, AND THAT IS WHAT MAKES THE ONE-FLAG DEMO
// WORK ON THE CLUSTERS IT IS FOR.
//
// `local-path` is the only storage class rancher-desktop, k3d, kind and
// minikube ship, and it refuses an RWX claim outright — so the demo's context
// claim sat Pending, no runtime pod was created, and the conversation waited
// forever. The documented workaround turned persistence OFF, buying a working
// demo by removing the thing being demonstrated.
//
// The default is EMPTY rather than a mode because an empty list is the one
// thing a chart can tell apart from a value somebody typed, which is what keeps
// an explicit ReadWriteMany working under demo mode too.
func TestDemoModeAsksForReadWriteOnce(t *testing.T) {
	demo := claimDoc(t, helmTemplate(t, "--set", "global.demo.enabled=true"), "agentops-context")
	if !strings.Contains(demo, "- ReadWriteOnce") {
		t.Errorf("demo mode must render a ReadWriteOnce context claim:\n%s", demo)
	}

	ordinary := claimDoc(t, helmTemplate(t), "agentops-context")
	if !strings.Contains(ordinary, "- ReadWriteMany") {
		t.Errorf("an ordinary install must be unchanged at ReadWriteMany:\n%s", ordinary)
	}

	typed := claimDoc(t, helmTemplate(t,
		"--set", "global.demo.enabled=true",
		"--set", "persistence.context.accessModes={ReadWriteMany}"), "agentops-context")
	if !strings.Contains(typed, "- ReadWriteMany") {
		t.Errorf("an explicit mode must win under demo mode:\n%s", typed)
	}
}

// The ollama bundle is the SECOND vendor runtime, in the claude bundle's exact
// shape: off by default, one AgentRuntime through the parent's renderer, no
// substrate. Enabled, it inherits the defaults and carries only what names the
// vendor — the image, the endpoint and model as env, and its own sync paths.
func TestOllamaBundleRendersOneRuntimeAndNoSubstrate(t *testing.T) {
	out := helmTemplate(t, "--set", "ollama.enabled=true",
		"--set", "ollama.endpoint=http://ollama.ollama.svc:11434",
		"--set", "ollama.model=qwen2.5:14b")
	if n := strings.Count(out, "\nkind: AgentRuntime\n"); n != 3 {
		t.Fatalf("want claude, ollama and the default copy, got %d", n)
	}
	var rt string
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: AgentRuntime\n") && strings.Contains(doc, "\n  name: ollama\n") {
			rt = doc
		}
	}
	if rt == "" {
		t.Fatal("no AgentRuntime named ollama rendered")
	}
	for _, want := range []string{
		`image: "ghcr.io/kostiantyn-matsebora/agentops-runtime-ollama:`,
		"serviceAccountName: agentops-runtime\n", // the floor, inherited
		"contextStorage: volume\n",
		"idleTtlMinutes: 1\n", // the release default, not the CRD's 10
		"- .agentops/contexts/**\n",
		"name: OLLAMA_URL\n      value: http://ollama.ollama.svc:11434\n",
		"name: OLLAMA_MODEL\n      value: qwen2.5:14b\n",
		"name: OLLAMA_NUM_CTX\n      value: \"8192\"\n",
	} {
		if !strings.Contains(rt, want) {
			t.Errorf("ollama runtime lacks %q:\n%s", want, rt)
		}
	}
	if strings.Contains(rt, ".claude/projects") {
		t.Error("the ollama runtime must not inherit claude-code's sync paths")
	}
	// no substrate: the ServiceAccount count is unchanged from the default render
	if got, want := strings.Count(out, "kind: ServiceAccount\n"), strings.Count(helmTemplate(t), "kind: ServiceAccount\n"); got != want {
		t.Errorf("the bundle must render no ServiceAccount: %d vs %d", got, want)
	}
}

// Enabled without an endpoint, the render FAILS naming the key. A runtime
// pointed at nothing starts fine and fails every run, which reads as a broken
// model rather than a missing value. The MODEL is optional: unset, the runtime
// uses the server's only pulled model and fails its runs naming the choices
// when there are several.
func TestOllamaBundleRequiresEndpoint(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "ollama.enabled=true"}, "ollama.endpoint is required"},
	} {
		if out := helmTemplateErr(t, tc.args...); !strings.Contains(out, tc.want) {
			t.Errorf("%v: want %q, got %s", tc.args, tc.want, out)
		}
	}
}

// WHICH RUNTIME IS `default` IS A FLAG, OR THE FIRST CONFIGURED. Every runtime
// renders under its own name and the parent renders one more CR named
// `default`, a copy of the flagged one, annotated with its source. One runtime
// alone is therefore always the default; the claude bundle off and the ollama
// one on needs no rename; two flags is refused.
func TestDefaultRuntimeIsTheFlaggedOrFirstConfigured(t *testing.T) {
	ollama := []string{"--set", "ollama.enabled=true",
		"--set", "ollama.endpoint=http://ollama.ollama.svc:11434",
		"--set", "ollama.model=qwen2.5:14b",
		"--set", "global.demo.enabled=true"} // a route naming no runtimeRef
	// ollama alone: it is the default, under its own name plus the copy
	out := helmTemplate(t, append(ollama, "--set", "claude.enabled=false")...)
	if doc, src := defaultRuntimeDoc(out); src != "ollama" || !strings.Contains(doc, "name: OLLAMA_URL") {
		t.Errorf("ollama alone must be copied as default, got source %q", src)
	}
	if strings.Count(out, "\nkind: AgentRuntime\n") != 2 {
		t.Error("ollama alone renders exactly ollama and default")
	}
	// both, none flagged: the first configured — claude — is the default
	if _, src := defaultRuntimeDoc(helmTemplate(t, ollama...)); src != "claude" {
		t.Errorf("with both and no flag the first configured is default, got %q", src)
	}
	// both, ollama flagged: the flag wins
	if doc, src := defaultRuntimeDoc(helmTemplate(t, append(ollama, "--set", "ollama.default=true")...)); src != "ollama" || strings.Contains(doc, "kind: Secret") {
		t.Errorf("the flag must move the default, got %q", src)
	}
	// the copy carries no Secret of its own, even when the source has a token
	if out := helmTemplate(t, "--set", "claude.credentialsSecret.token=x"); strings.Count(out, "kind: Secret\nmetadata:\n  name: agentops-claude\n") != 1 {
		t.Error("the default copy must not render a second credential Secret")
	}
	// two flags: refused by name
	two := append(ollama, "--set", "ollama.default=true", "--set", "claude.default=true")
	if out := helmTemplateErr(t, two...); !strings.Contains(out, "2 runtimes are flagged") {
		t.Errorf("two flagged defaults must fail naming both, got %s", out)
	}
	// nothing declared and a route needing default: still refused
	if out := helmTemplateErr(t, "--set", "claude.enabled=false", "--set", "global.demo.enabled=true"); !strings.Contains(out, "Declared runtimes: (none)") {
		t.Errorf("no runtime at all must fail, got %s", out)
	}
}

// The copilot bundle is the THIRD vendor runtime, in the ollama bundle's exact
// shape: off by default, one AgentRuntime through the parent's renderer, no
// substrate. Enabled, it inherits the defaults and carries only what names the
// vendor — the image, the credential as env, the model and credit ceiling as
// env, and its own sync paths.
func TestCopilotBundleRendersOneRuntimeAndNoSubstrate(t *testing.T) {
	out := helmTemplate(t, "--set", "copilot.enabled=true",
		"--set", "copilot.credentialsSecret.token=ghp_placeholder",
		"--set", "copilot.model=gpt-5",
		"--set", "copilot.maxAiCredits=50")
	if n := strings.Count(out, "\nkind: AgentRuntime\n"); n != 3 {
		t.Fatalf("want claude, copilot and the default copy, got %d", n)
	}
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "copilot")
	if rt == "" {
		t.Fatal("no AgentRuntime named copilot rendered")
	}
	assertCopilotRuntimeShape(t, rt)
	secret := findDocByKindAndMetaName(out, "Secret", "agentops-copilot")
	if secret == "" || !strings.Contains(secret, "githubToken: \"ghp_placeholder\"") {
		t.Errorf("a supplied token must render the credential Secret:\n%s", secret)
	}
	// no substrate: the ServiceAccount count is unchanged from the default render
	if got, want := strings.Count(out, "kind: ServiceAccount\n"), strings.Count(helmTemplate(t), "kind: ServiceAccount\n"); got != want {
		t.Errorf("the bundle must render no ServiceAccount: %d vs %d", got, want)
	}
}

// findDocByKindAndMetaName returns the first doc whose kind and
// metadata.name match, anchored on "\n  name: <name>\n" (the standard
// 2-space-indented metadata block Helm renders). Empty when none match —
// callers decide whether that is an error.
func findDocByKindAndMetaName(rendered, kind, name string) string {
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "kind: "+kind+"\n") && strings.Contains(doc, "\n  name: "+name+"\n") {
			return doc
		}
	}
	return ""
}

func assertCopilotRuntimeShape(t *testing.T, rt string) {
	t.Helper()
	for _, want := range []string{
		`image: "ghcr.io/kostiantyn-matsebora/agentops-runtime-copilot:`,
		"serviceAccountName: agentops-runtime\n", // the floor, inherited
		"contextStorage: volume\n",
		"idleTtlMinutes: 1\n", // the release default, not the CRD's 10
		"- .copilot/session-state/**\n",
		"name: COPILOT_MODEL\n      value: gpt-5\n",
		"name: COPILOT_MAX_AI_CREDITS\n      value: \"50\"\n",
		// No trailing newline: Helm 3 closes a document with `---` on the very next
		// line, so the last line of a doc carries none after splitDocs; Helm 4
		// leaves a blank line. An assertion on the last line must not care.
		"name: COPILOT_GITHUB_TOKEN\n      valueFrom:\n        secretKeyRef:\n          key: githubToken\n          name: agentops-copilot",
	} {
		if !strings.Contains(rt, want) {
			t.Errorf("copilot runtime lacks %q:\n%s", want, rt)
		}
	}
	if strings.Contains(rt, ".claude/projects") {
		t.Error("the copilot runtime must not inherit claude-code's sync paths")
	}
}

// Without a token the runtime references the Secret by name and creates
// nothing; without a model or a credit ceiling neither env entry renders, so
// the runtime's own defaults apply. The reference bundle off and this one on
// makes it the default with no rename.
func TestCopilotBundleDefaultsAndBecomesDefault(t *testing.T) {
	out := helmTemplate(t, "--set", "copilot.enabled=true")
	for _, doc := range splitDocs(out) {
		assertCopilotBundleDefaultDoc(t, doc)
	}
	alone := helmTemplate(t, "--set", "copilot.enabled=true", "--set", "claude.enabled=false")
	if doc, src := defaultRuntimeDoc(alone); src != "copilot" || !strings.Contains(doc, "COPILOT_GITHUB_TOKEN") {
		t.Errorf("copilot alone must be copied as default with its env, got source %q", src)
	}
	if strings.Count(alone, "\nkind: AgentRuntime\n") != 2 {
		t.Error("copilot alone renders exactly copilot and default")
	}
}

// assertCopilotBundleDefaultDoc checks one rendered doc against the
// no-token-no-model-no-ceiling default shape.
func assertCopilotBundleDefaultDoc(t *testing.T, doc string) {
	t.Helper()
	if strings.Contains(doc, "kind: Secret\n") && strings.Contains(doc, "agentops-copilot") {
		t.Error("no token supplied, so no Secret may render")
	}
	if !strings.Contains(doc, "kind: AgentRuntime\n") || !strings.Contains(doc, "\n  name: copilot\n") {
		return
	}
	for _, absent := range []string{"COPILOT_MODEL", "COPILOT_MAX_AI_CREDITS"} {
		if strings.Contains(doc, absent) {
			t.Errorf("unset %s must not render", absent)
		}
	}
	if !strings.Contains(doc, "name: agentops-copilot") {
		t.Error("the runtime must reference the credential Secret by name")
	}
}

// defaultRuntimeDoc returns the rendered `default` AgentRuntime and the name of
// the runtime it was copied from.
func defaultRuntimeDoc(out string) (string, string) {
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: AgentRuntime\n") && strings.Contains(doc, "\n  name: default\n") {
			src := ""
			for _, line := range strings.Split(doc, "\n") {
				if strings.Contains(line, "agentops.dev/default-of:") {
					src = strings.Trim(strings.TrimSpace(strings.SplitN(line, ":", 2)[1]), `"`)
				}
			}
			return doc, src
		}
	}
	return "", ""
}

// The pi bundle is the FOURTH vendor runtime (fifth AgentRuntime overall),
// model-agnostic rather than one vendor's account: `provider`+`model`+the
// credential become env the shared renderer composes, through
// `agentops.piRuntimeEntry` (chart/templates/_helpers.tpl), in the ollama/
// copilot bundles' own exact shape — off by default, one AgentRuntime through
// the parent's renderer, no substrate.
func TestPiBundleRendersOneRuntimeAndNoSubstrate(t *testing.T) {
	out := helmTemplate(t, "--set", "pi.enabled=true",
		"--set", "pi.provider=anthropic",
		"--set", "pi.model=claude-sonnet-5",
		"--set", "pi.credentialsSecret.token=sk-placeholder")
	if n := strings.Count(out, "\nkind: AgentRuntime\n"); n != 3 {
		t.Fatalf("want claude, pi and the default copy, got %d", n)
	}
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if rt == "" {
		t.Fatal("no AgentRuntime named pi rendered")
	}
	assertPiRuntimeShape(t, rt)
	secret := findDocByKindAndMetaName(out, "Secret", "agentops-pi")
	if secret == "" || !strings.Contains(secret, "apiKey: \"sk-placeholder\"") {
		t.Errorf("a supplied token must render the credential Secret:\n%s", secret)
	}
	// no substrate: the ServiceAccount count is unchanged from the default render
	if got, want := strings.Count(out, "kind: ServiceAccount\n"), strings.Count(helmTemplate(t), "kind: ServiceAccount\n"); got != want {
		t.Errorf("the bundle must render no ServiceAccount: %d vs %d", got, want)
	}
	// the claude bundle stays on here too (no --set claude.enabled=false), so
	// claude -- never pi -- is still the one `default` copies: the FIRST
	// configured runtime wins with neither flagged (wiring.md's precedence,
	// mirrored here against a second real vendor rather than just ollama).
	if _, src := defaultRuntimeDoc(out); src != "pi" {
		t.Errorf("pi ships flagged default, so with it on beside the reference runtime it is the default, got %q", src)
	}
}

// `pi.piCode` is the one boolean that turns the pi-code package off. It reaches
// the runtime as PI_CODE_ENABLED, and is not a field the AgentRuntime carries.
func TestPiBundlePiCodeFlagReachesTheRuntimeAsEnv(t *testing.T) {
	base := []string{"--set", "pi.enabled=true", "--set", "pi.provider=anthropic", "--set", "pi.model=claude-sonnet-5"}
	off := findDocByKindAndMetaName(helmTemplate(t, append(base, "--set", "pi.piCode=false")...), "AgentRuntime", "pi")
	if !strings.Contains(off, "name: PI_CODE_ENABLED\n      value: \"false\"\n") {
		t.Errorf("pi.piCode=false must render PI_CODE_ENABLED=false:\n%s", off)
	}
	on := findDocByKindAndMetaName(helmTemplate(t, base...), "AgentRuntime", "pi")
	if !strings.Contains(on, "name: PI_CODE_ENABLED\n      value: \"true\"\n") {
		t.Errorf("pi-code must be on when the key is not set:\n%s", on)
	}
	if strings.Contains(on, "piCode") {
		t.Errorf("piCode is a chart value, never an AgentRuntime field:\n%s", on)
	}
}

// `pi.env` is laid OVER the generated entries. A name it states replaces the
// generated one, so no name appears twice: a duplicate in the env list breaks
// server-side apply, which keys the list on the name.
func TestPiEnvOverlaysReplaceGeneratedNamesWithoutDuplicates(t *testing.T) {
	rt := findDocByKindAndMetaName(helmTemplateDefaults(t,
		"--set", "pi.env[0].name=PI_MODEL", "--set", "pi.env[0].value=other-model",
		"--set", "pi.env[1].name=PI_RUN_TIMEOUT_S", "--set-string", "pi.env[1].value=60"), "AgentRuntime", "pi")
	if rt == "" {
		t.Fatal("no AgentRuntime named pi rendered")
	}
	if n := strings.Count(rt, "name: PI_MODEL\n"); n != 1 {
		t.Errorf("PI_MODEL must appear exactly once, got %d:\n%s", n, rt)
	}
	// PI_RUN_TIMEOUT_S carries no trailing newline: it is the last line of the
	// doc, and splitDocs's "\n---\n" separator consumes it under Helm 3.
	for _, want := range []string{"name: PI_MODEL\n      value: other-model\n", "name: PI_RUN_TIMEOUT_S\n      value: \"60\"", "name: PI_PROVIDER\n      value: anthropic\n"} {
		if !strings.Contains(rt, want) {
			t.Errorf("pi runtime lacks %q:\n%s", want, rt)
		}
	}
}

func assertPiRuntimeShape(t *testing.T, rt string) {
	t.Helper()
	for _, want := range []string{
		`image: "ghcr.io/kostiantyn-matsebora/agentops-runtime-pi:`,
		"serviceAccountName: agentops-runtime\n", // the floor, inherited
		"contextStorage: volume\n",
		"idleTtlMinutes: 1\n", // the release default, not the CRD's 10
		"- .pi/agent/sessions/**\n",
		"name: PI_PROVIDER\n      value: anthropic\n",
		"name: PI_MODEL\n      value: claude-sonnet-5\n",
		"name: PI_API_KEY\n      valueFrom:\n        secretKeyRef:\n          key: apiKey\n          name: agentops-pi",
		"name: PI_CODE_ENABLED\n      value: \"true\"\n", // on by default
	} {
		if !strings.Contains(rt, want) {
			t.Errorf("pi runtime lacks %q:\n%s", want, rt)
		}
	}
	if strings.Contains(rt, ".claude/projects") {
		t.Error("the pi runtime must not inherit claude-code's sync paths")
	}
}

// Enabled with neither required key set, the render FAILS naming the first
// one it reaches (provider) -- pi talks to many model providers through one
// SDK and has none to fall back on, unlike copilot's account-level default.
// Enabled with a provider but no model, it fails naming the second.
func TestPiBundleRequiresProviderAndModel(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "pi.enabled=true", "--set", "pi.provider="}, "pi.provider is required"},
		{[]string{"--set", "pi.enabled=true", "--set", "pi.model="}, "pi.model is required"},
	} {
		if out := helmTemplateErr(t, tc.args...); !strings.Contains(out, tc.want) {
			t.Errorf("%v: want %q, got %s", tc.args, tc.want, out)
		}
	}
}

// Without a token the runtime still references the Secret by name (the
// shared renderer's `credentialsSecret.name` default) and creates nothing;
// the reference bundle off and this one on makes it the default with no
// rename, same as every other vendor runtime.
func TestPiBundleDefaultsAndBecomesDefault(t *testing.T) {
	out := helmTemplate(t, "--set", "pi.enabled=true",
		"--set", "pi.provider=anthropic", "--set", "pi.model=claude-sonnet-5")
	if strings.Contains(out, "kind: Secret\nmetadata:\n  name: agentops-pi\n") {
		t.Error("no token supplied, so no Secret may render")
	}
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if rt == "" || !strings.Contains(rt, "name: agentops-pi") {
		t.Errorf("the runtime must still reference the credential Secret by name:\n%s", rt)
	}
	alone := helmTemplate(t, "--set", "pi.enabled=true",
		"--set", "pi.provider=anthropic", "--set", "pi.model=claude-sonnet-5",
		"--set", "claude.enabled=false")
	if doc, src := defaultRuntimeDoc(alone); src != "pi" || !strings.Contains(doc, "PI_PROVIDER") {
		t.Errorf("pi alone must be copied as default with its env, got source %q", src)
	}
	if strings.Count(alone, "\nkind: AgentRuntime\n") != 2 {
		t.Error("pi alone renders exactly pi and default")
	}
}

// Turning the pi bundle off must leave none of its artifacts, and stating it
// off must render the same as the test baseline. Isolated to the pi bundle's
// own possible artifacts (an AgentRuntime named pi, its default copy, its
// credential Secret) rather than the whole rendered output, which carries
// unrelated per-run randomness (generated tokens/salts on other bundles) that
// would make a byte-for-byte comparison of everything noise.
func TestPiBundleOffRendersNoArtifacts(t *testing.T) {
	explicit := piBundleDocs(helmTemplateDefaults(t, "--set", "pi.enabled=false"))
	baseline := piBundleDocs(helmTemplate(t))
	if explicit != baseline {
		t.Fatalf("the test baseline must render exactly what pi.enabled=false renders:\n%s\nvs\n%s", baseline, explicit)
	}
	if explicit != "" {
		t.Fatalf("the pi bundle must render no artifact while off:\n%s", explicit)
	}
	if n := strings.Count(helmTemplateDefaults(t, "--set", "pi.enabled=false"), "\nkind: AgentRuntime\n"); n != 2 {
		t.Fatalf("want exactly the claude runtime and its default copy while pi is off, got %d", n)
	}
}

// Out of the box, with no values at all, pi is on and is what `default` copies:
// provider anthropic, model claude-sonnet-5, the credential referenced by Secret
// name. The reference runtime stays beside it, selectable by name. Each lever
// hands the default back.
func TestPiIsTheDefaultRuntimeOutOfTheBox(t *testing.T) {
	out := helmTemplateDefaults(t)
	if n := strings.Count(out, "\nkind: AgentRuntime\n"); n != 3 {
		t.Fatalf("want pi, claude and the default copy, got %d", n)
	}
	doc, src := defaultRuntimeDoc(out)
	if src != "pi" {
		t.Fatalf("the default runtime must be a copy of pi, got %q", src)
	}
	for _, want := range []string{"name: PI_PROVIDER\n      value: anthropic\n", "name: PI_MODEL\n      value: claude-sonnet-5\n", "name: agentops-pi"} {
		if !strings.Contains(doc, want) {
			t.Errorf("the default runtime lacks %q:\n%s", want, doc)
		}
	}
	if findDocByKindAndMetaName(out, "AgentRuntime", "claude") == "" {
		t.Error("the claude runtime must still render, selectable with runtimeRef: claude")
	}
	if _, src := defaultRuntimeDoc(helmTemplateDefaults(t, "--set", "pi.default=false")); src != "claude" {
		t.Errorf("pi.default=false must hand the default back to the first configured runtime, got %q", src)
	}
	off := helmTemplateDefaults(t, "--set", "pi.enabled=false")
	if _, src := defaultRuntimeDoc(off); src != "claude" || strings.Count(off, "\nkind: AgentRuntime\n") != 2 {
		t.Errorf("pi.enabled=false must leave claude as the default alone, got %q", src)
	}
}

// ---- Alibaba Cloud (Qwen) provider ----------------------------------------
//
// `pi.alibabaCloud` is OFF by default. When on, its provider, model, limits
// and credential REPLACE the top-level Anthropic ones for this runtime, in
// ONE helper both the bundle's own CR and the parent's `default` copy read.
// The provider id is one the `pi-alibaba-models` extension registers
// (`alibaba-plan` or `alibaba-cloud`). The runtime loads that extension and
// registers its providers into the standalone ModelRuntime, so the extension
// owns the catalog, endpoint and API shape. The chart's limits ride the SDK's
// modelOverrides layer over that catalog, never replacing it.

// Out of the box nothing about Alibaba renders: the pi runtime and its
// default copy stay Anthropic, and no Alibaba Secret exists.
func TestPiAlibabaCloudIsOffByDefault(t *testing.T) {
	out := helmTemplateDefaults(t)
	def, src := defaultRuntimeDoc(out)
	if src != "pi" {
		t.Fatalf("the default runtime must be a copy of pi, got %q", src)
	}
	for _, rt := range []string{findDocByKindAndMetaName(out, "AgentRuntime", "pi"), def} {
		// No trailing newline on the last one: PI_API_KEY's secretKeyRef.name
		// is the last field of the doc, so splitDocs leaves it with none on
		// Helm 3 (see assertCopilotRuntimeShape's own comment on this).
		for _, want := range []string{"name: PI_PROVIDER\n      value: anthropic\n", "name: PI_MODEL\n      value: claude-sonnet-5\n", "name: agentops-pi"} {
			if !strings.Contains(rt, want) {
				t.Errorf("the disabled default must stay Anthropic, lacks %q:\n%s", want, rt)
			}
		}
		if strings.Contains(rt, "qwen") || strings.Contains(rt, "agentops-pi-alibaba") || strings.Contains(rt, "PI_ALIBABA_ENABLED") {
			t.Errorf("nothing about Alibaba may render while disabled:\n%s", rt)
		}
	}
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi-alibaba"); s != "" {
		t.Errorf("no Alibaba Secret may render while disabled:\n%s", s)
	}
}

// Enabled, the pi-alibaba-models extension's provider id and the Qwen 3.7 Max
// Plan catalog limits reach the runtime, the extension gate and region are on,
// the credential Secret is the Alibaba one, and the `default` copy carries the
// SAME env -- one helper, two CRs, no drift.
func TestPiAlibabaCloudEnabledRendersQwenDefaults(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.alibabaCloud.enabled=true",
		"--set", "pi.alibabaCloud.credentialsSecret.token=sk-placeholder")
	def, src := defaultRuntimeDoc(out)
	if src != "pi" {
		t.Fatalf("the default runtime must be a copy of pi, got %q", src)
	}
	wants := []string{
		"name: PI_PROVIDER\n      value: alibaba-plan\n",
		"name: PI_MODEL\n      value: qwen3.7-max\n",
		"name: PI_ALIBABA_ENABLED\n      value: \"true\"\n",
		"name: PI_ALIBABA_REGION\n      value: international\n",
		"name: PI_CONTEXT_WINDOW\n      value: \"1048576\"\n",
		"name: PI_MAX_TOKENS\n      value: \"65536\"\n",
		"name: PI_API_KEY\n      valueFrom:\n        secretKeyRef:\n          key: apiKey\n          name: agentops-pi-alibaba",
	}
	for _, doc := range []string{findDocByKindAndMetaName(out, "AgentRuntime", "pi"), def} {
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("the enabled runtime lacks %q:\n%s", want, doc)
			}
		}
	}
	secret := findDocByKindAndMetaName(out, "Secret", "agentops-pi-alibaba")
	if secret == "" || !strings.Contains(secret, "apiKey: \"sk-placeholder\"") {
		t.Errorf("a supplied token must render the Alibaba credential Secret:\n%s", secret)
	}
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi"); s != "" {
		t.Errorf("the Anthropic Secret must not render while Alibaba is the active credential:\n%s", s)
	}
}

// Without a token the runtime still references the Alibaba Secret by name
// and creates nothing -- the same posture as the top-level credential.
func TestPiAlibabaCloudEnabledWithoutTokenReferencesOnly(t *testing.T) {
	out := helmTemplateDefaults(t, "--set", "pi.alibabaCloud.enabled=true")
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi-alibaba"); s != "" {
		t.Errorf("no token supplied, so no Secret may render:\n%s", s)
	}
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if !strings.Contains(rt, "name: agentops-pi-alibaba") {
		t.Errorf("the runtime must still reference the Alibaba Secret by name:\n%s", rt)
	}
}

// The active credential is Alibaba's OWN. A missing alibabaCloud.credentialsSecret
// must never fall back to the Anthropic one: the env loses PI_API_KEY and the
// runtime fails at START naming it, instead of silently sending an Anthropic
// key to a Qwen endpoint.
//
// Nulling the WHOLE credentialsSecret map (`=null`) cannot reach this: Helm
// coalesces a subchart's own values.yaml defaults onto whatever an outside
// --set/--values left null, so the subchart's own default name always wins
// regardless of depth (a minimal two-chart reproduction confirmed this is
// Helm's own coalesce behaviour, not a template bug here). An explicit empty
// STRING for the leaf is a real value, not an absence, so it is never
// refilled from the default.
func TestPiAlibabaCloudNeverFallsBackToTheAnthropicCredential(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.alibabaCloud.enabled=true",
		"--set", "pi.alibabaCloud.credentialsSecret.name=",
		"--set", "pi.credentialsSecret.token=sk-anthropic")
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if strings.Contains(rt, "PI_API_KEY") {
		t.Errorf("a missing Alibaba credential must render no PI_API_KEY, never the Anthropic one:\n%s", rt)
	}
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi"); s != "" {
		t.Errorf("the Anthropic Secret must not render while Alibaba is active:\n%s", s)
	}
}

// Every field is overridable: the Cloud provider, another catalog model, the
// China region, an explicit endpoint and API format, other limits, another
// Secret name and key.
func TestPiAlibabaCloudOverridesReachTheRuntime(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.alibabaCloud.enabled=true",
		"--set", "pi.alibabaCloud.provider=alibaba-cloud",
		"--set", "pi.alibabaCloud.model=qwen3.8-max",
		"--set", "pi.alibabaCloud.region=china",
		"--set", "pi.alibabaCloud.cloudApiFormat=openai-completions",
		"--set", "pi.alibabaCloud.planOpenAI=http://proxy.example.com/v1",
		"--set", "pi.alibabaCloud.contextWindow=262144",
		"--set", "pi.alibabaCloud.maxOutputTokens=65536",
		"--set", "pi.alibabaCloud.credentialsSecret.name=my-qwen",
		"--set", "pi.alibabaCloud.credentialsSecret.key=token",
		"--set", "pi.alibabaCloud.credentialsSecret.token=sk-x")
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	for _, want := range []string{
		"name: PI_PROVIDER\n      value: alibaba-cloud\n",
		"name: PI_MODEL\n      value: qwen3.8-max\n",
		"name: PI_ALIBABA_REGION\n      value: china\n",
		"name: PI_ALIBABA_CLOUD_API_FORMAT\n      value: openai-completions\n",
		"name: PI_ALIBABA_PLAN_OPENAI\n      value: http://proxy.example.com/v1\n",
		"name: PI_CONTEXT_WINDOW\n      value: \"262144\"\n",
		"name: PI_MAX_TOKENS\n      value: \"65536\"\n",
		"name: PI_API_KEY\n      valueFrom:\n        secretKeyRef:\n          key: token\n          name: my-qwen",
	} {
		if !strings.Contains(rt, want) {
			t.Errorf("the override must reach the runtime, lacks %q:\n%s", want, rt)
		}
	}
	secret := findDocByKindAndMetaName(out, "Secret", "my-qwen")
	if secret == "" || !strings.Contains(secret, "token: \"sk-x\"") {
		t.Errorf("the overridden Secret must render with its own key:\n%s", secret)
	}
}

// 0 leaves the model entry bare, so the SDK keeps its own catalog limits --
// the same meaning the top-level limits carry.
func TestPiAlibabaCloudBareLimitsRenderNoEnv(t *testing.T) {
	rt := findDocByKindAndMetaName(helmTemplateDefaults(t,
		"--set", "pi.alibabaCloud.enabled=true",
		"--set", "pi.alibabaCloud.contextWindow=0",
		"--set", "pi.alibabaCloud.maxOutputTokens=0"), "AgentRuntime", "pi")
	if strings.Contains(rt, "PI_CONTEXT_WINDOW") || strings.Contains(rt, "PI_MAX_TOKENS") {
		t.Errorf("0 must render no limit env:\n%s", rt)
	}
}

// An empty provider or model fails the render naming the key. No invented
// fallback id: an id the SDK does not ship crashes the pod at startup.
func TestPiAlibabaCloudEmptyProviderOrModelFailsTheRender(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "pi.alibabaCloud.enabled=true", "--set", "pi.alibabaCloud.provider="}, "pi.alibabaCloud.provider is required"},
		{[]string{"--set", "pi.alibabaCloud.enabled=true", "--set", "pi.alibabaCloud.model="}, "pi.alibabaCloud.model is required"},
	} {
		if out := helmTemplateDefaultsErr(t, tc.args...); !strings.Contains(out, tc.want) {
			t.Errorf("%v: want %q, got %s", tc.args, tc.want, out)
		}
	}
}

// `pi.env` still lays OVER the generated entries while Alibaba is active: a
// name it states replaces the generated one, exactly once.
func TestPiAlibabaCloudEnvOverlayStillWins(t *testing.T) {
	rt := findDocByKindAndMetaName(helmTemplateDefaults(t,
		"--set", "pi.alibabaCloud.enabled=true",
		"--set", "pi.env[0].name=PI_MODEL", "--set", "pi.env[0].value=other-model"), "AgentRuntime", "pi")
	if n := strings.Count(rt, "name: PI_MODEL\n"); n != 1 {
		t.Errorf("PI_MODEL must appear exactly once, got %d:\n%s", n, rt)
	}
	// No trailing newline on the overlay's own value: a `pi.env` entry is
	// appended LAST, after PI_API_KEY, so it is the doc's last line and
	// splitDocs leaves it with none on Helm 3 (same gotcha as
	// assertCopilotRuntimeShape's own last-line assertion).
	for _, want := range []string{"name: PI_MODEL\n      value: other-model", "name: PI_PROVIDER\n      value: alibaba-plan\n"} {
		if !strings.Contains(rt, want) {
			t.Errorf("the overlay must win without losing the provider, lacks %q:\n%s", want, rt)
		}
	}
}

// ---- Strata provider -------------------------------------------------------
//
// `pi.strata` is OFF by default. When on, its model, baseUrl, limits and
// credential REPLACE the top-level Anthropic ones for this runtime, in ONE
// helper both the bundle's own CR and the parent's `default` copy read. The
// provider id is fixed (`strata`, what the pi-strata extension registers); the
// extension discovers the catalog and owns it, and the chart's limits ride the
// SDK's modelOverrides layer over it.

// Out of the box nothing about Strata renders: the pi runtime and its default
// copy stay Anthropic, and no Strata Secret exists.
func TestPiStrataIsOffByDefault(t *testing.T) {
	out := helmTemplateDefaults(t)
	def, src := defaultRuntimeDoc(out)
	if src != "pi" {
		t.Fatalf("the default runtime must be a copy of pi, got %q", src)
	}
	for _, rt := range []string{findDocByKindAndMetaName(out, "AgentRuntime", "pi"), def} {
		if strings.Contains(rt, "PI_STRATA") || strings.Contains(rt, "agentops-pi-strata") {
			t.Errorf("nothing about Strata may render while disabled:\n%s", rt)
		}
		if !strings.Contains(rt, "name: PI_PROVIDER\n      value: anthropic\n") {
			t.Errorf("the disabled default must stay Anthropic:\n%s", rt)
		}
	}
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi-strata"); s != "" {
		t.Errorf("no Strata Secret may render while disabled:\n%s", s)
	}
}

// Enabled, the fixed provider id, the chosen model, the endpoint and the
// feature knobs reach the runtime, the credential Secret is the Strata one,
// and the `default` copy carries the SAME env -- one helper, two CRs, no drift.
func TestPiStrataEnabledRendersStrataDefaults(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=strata-test",
		"--set", "pi.strata.baseUrl=http://strata.example.com:8080/v1",
		"--set", "pi.strata.credentialsSecret.token=sk-placeholder")
	def, src := defaultRuntimeDoc(out)
	if src != "pi" {
		t.Fatalf("the default runtime must be a copy of pi, got %q", src)
	}
	wants := []string{
		"name: PI_PROVIDER\n      value: strata\n",
		"name: PI_MODEL\n      value: strata-test\n",
		"name: PI_STRATA_ENABLED\n      value: \"true\"\n",
		"name: PI_STRATA_BASE_URL\n      value: http://strata.example.com:8080/v1\n",
		"name: PI_STRATA_SESSION\n      value: \"true\"\n",
		"name: PI_MAX_TOKENS\n      value: \"32768\"\n",
		"name: PI_API_KEY\n      valueFrom:\n        secretKeyRef:\n          key: apiKey\n          name: agentops-pi-strata",
	}
	for _, doc := range []string{findDocByKindAndMetaName(out, "AgentRuntime", "pi"), def} {
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("the enabled runtime lacks %q:\n%s", want, doc)
			}
		}
	}
	secret := findDocByKindAndMetaName(out, "Secret", "agentops-pi-strata")
	if secret == "" || !strings.Contains(secret, "apiKey: \"sk-placeholder\"") {
		t.Errorf("a supplied token must render the Strata credential Secret:\n%s", secret)
	}
}

// Without a token the runtime still references the Strata Secret by name and
// creates nothing -- the same posture as the top-level credential.
func TestPiStrataEnabledWithoutTokenReferencesOnly(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=m",
		"--set", "pi.strata.baseUrl=http://strata.example.com/v1")
	if s := findDocByKindAndMetaName(out, "Secret", "agentops-pi-strata"); s != "" {
		t.Errorf("no token supplied, so no Secret may render:\n%s", s)
	}
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if !strings.Contains(rt, "name: agentops-pi-strata") {
		t.Errorf("the runtime must still reference the Strata Secret by name:\n%s", rt)
	}
}

// The active credential is Strata's OWN, never a fall back to the Anthropic one.
// See TestPiAlibabaCloudNeverFallsBackToTheAnthropicCredential's own comment
// on why the leaf name is emptied rather than the whole map nulled.
func TestPiStrataNeverFallsBackToTheAnthropicCredential(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=m",
		"--set", "pi.strata.baseUrl=http://strata.example.com/v1",
		"--set", "pi.strata.credentialsSecret.name=",
		"--set", "pi.credentialsSecret.token=sk-anthropic")
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	if strings.Contains(rt, "PI_API_KEY") {
		t.Errorf("a missing Strata credential must render no PI_API_KEY, never the Anthropic one:\n%s", rt)
	}
}

// Every feature knob is overridable and reaches the runtime as its env.
func TestPiStrataOverridesReachTheRuntime(t *testing.T) {
	out := helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=other-model",
		"--set", "pi.strata.baseUrl=http://strata.example.com:9931/v1",
		"--set", "pi.strata.contextWindow=65536",
		"--set", "pi.strata.maxOutputTokens=16384",
		"--set", "pi.strata.session=false",
		"--set", "pi.strata.priority=-3",
		"--set", "pi.strata.prefix=system",
		"--set", "pi.strata.credentialsSecret.name=my-strata",
		"--set", "pi.strata.credentialsSecret.key=token",
		"--set", "pi.strata.credentialsSecret.token=sk-x")
	rt := findDocByKindAndMetaName(out, "AgentRuntime", "pi")
	for _, want := range []string{
		"name: PI_MODEL\n      value: other-model\n",
		"name: PI_STRATA_BASE_URL\n      value: http://strata.example.com:9931/v1\n",
		"name: PI_CONTEXT_WINDOW\n      value: \"65536\"\n",
		"name: PI_MAX_TOKENS\n      value: \"16384\"\n",
		"name: PI_STRATA_SESSION\n      value: \"false\"\n",
		"name: PI_STRATA_PRIORITY\n      value: \"-3\"\n",
		"name: PI_STRATA_PREFIX\n      value: system\n",
		"name: PI_API_KEY\n      valueFrom:\n        secretKeyRef:\n          key: token\n          name: my-strata",
	} {
		if !strings.Contains(rt, want) {
			t.Errorf("the override must reach the runtime, lacks %q:\n%s", want, rt)
		}
	}
}

// 0 leaves the limit env out, so the extension's discovered catalog stands.
func TestPiStrataBareLimitsRenderNoEnv(t *testing.T) {
	rt := findDocByKindAndMetaName(helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=m",
		"--set", "pi.strata.baseUrl=http://strata.example.com/v1",
		"--set", "pi.strata.contextWindow=0",
		"--set", "pi.strata.maxOutputTokens=0"), "AgentRuntime", "pi")
	if strings.Contains(rt, "PI_CONTEXT_WINDOW") || strings.Contains(rt, "PI_MAX_TOKENS") {
		t.Errorf("0 must render no limit env:\n%s", rt)
	}
}

// A missing baseUrl or model fails the render naming the key. No invented
// fallback: Strata's endpoint and model are the server's own.
func TestPiStrataMissingBaseUrlOrModelFailsTheRender(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "pi.strata.enabled=true", "--set", "pi.strata.model=m"}, "pi.strata.baseUrl is required"},
		{[]string{"--set", "pi.strata.enabled=true", "--set", "pi.strata.baseUrl=http://strata.example.com/v1"}, "pi.strata.model is required"},
	} {
		if out := helmTemplateDefaultsErr(t, tc.args...); !strings.Contains(out, tc.want) {
			t.Errorf("%v: want %q, got %s", tc.args, tc.want, out)
		}
	}
}

// Strata and Alibaba are mutually exclusive: one provider per pi runtime.
func TestPiStrataAndAlibabaBothEnabledFails(t *testing.T) {
	out := helmTemplateDefaultsErr(t,
		"--set", "pi.strata.enabled=true", "--set", "pi.strata.model=m", "--set", "pi.strata.baseUrl=http://strata.example.com/v1",
		"--set", "pi.alibabaCloud.enabled=true")
	if !strings.Contains(out, "cannot both be enabled") {
		t.Errorf("enabling both providers must fail the render, got %s", out)
	}
}

// `pi.env` still lays OVER the generated entries while Strata is active.
func TestPiStrataEnvOverlayStillWins(t *testing.T) {
	rt := findDocByKindAndMetaName(helmTemplateDefaults(t,
		"--set", "pi.strata.enabled=true",
		"--set", "pi.strata.model=m",
		"--set", "pi.strata.baseUrl=http://strata.example.com/v1",
		"--set", "pi.env[0].name=PI_MODEL", "--set", "pi.env[0].value=other-model"), "AgentRuntime", "pi")
	if n := strings.Count(rt, "name: PI_MODEL\n"); n != 1 {
		t.Errorf("PI_MODEL must appear exactly once, got %d:\n%s", n, rt)
	}
	// No trailing newline on the overlay's own value -- see
	// TestPiAlibabaCloudEnvOverlayStillWins's own comment on why.
	for _, want := range []string{"name: PI_MODEL\n      value: other-model", "name: PI_PROVIDER\n      value: strata\n"} {
		if !strings.Contains(rt, want) {
			t.Errorf("the overlay must win without losing the provider, lacks %q:\n%s", want, rt)
		}
	}
}

// piBundleDocs isolates every rendered doc the pi bundle itself could have
// produced -- an AgentRuntime/Secret named for it, or a `default` copy
// sourced from it -- the same isolation telegramBundleDocs uses, for the same
// reason: the rest of a render carries randomness this bundle never touches.
func piBundleDocs(rendered string) string {
	var b strings.Builder
	for _, doc := range splitDocs(rendered) {
		if strings.Contains(doc, "\n  name: pi\n") || strings.Contains(doc, "agentops-pi") || strings.Contains(doc, `agentops.dev/default-of: "pi"`) {
			b.WriteString(doc)
			b.WriteString("\n---\n")
		}
	}
	return b.String()
}

// call-auth.yaml's gatewayToken is generated the same way adapterAuth.token
// and console.auth.uiToken are, so it owes the SAME property
// TestUpgradeRendersNoGeneratedCredential pins for those two: a cluster-less
// upgrade render must mint no fresh Secret at all, or a GitOps sync (or any
// `helm template --is-upgrade` with no cluster to `lookup`) would rotate the
// binding every time it ran, breaking channel-telegram's calls to the router
// until both sides picked up the same new token.
func TestTelegramGatewayTokenRendersNoGeneratedCredentialOnUpgrade(t *testing.T) {
	surface := []string{
		"--set", "telegram.enabled=true",
		"--set", "telegram.surface.enabled=true",
		"--set", "telegram.surface.chatId=-100",
		"--set", "telegram.surface.credentials.botToken=x",
	}
	out := helmTemplate(t, append(append([]string{}, surface...), "--is-upgrade")...)
	if doc := secretDoc(out, "agentops-telegram-gateway"); doc != "" {
		t.Fatalf("an upgrade with no existing Secret for lookup to see must render no gateway-binding Secret, got:\n%s", doc)
	}
}

// ...and the install side: a fresh install still must generate the Secret,
// carrying the keep policy so an upgrade dropping it from the manifest does
// not delete the live object.
func TestTelegramGatewayTokenGeneratesOnInstall(t *testing.T) {
	surface := []string{
		"--set", "telegram.enabled=true",
		"--set", "telegram.surface.enabled=true",
		"--set", "telegram.surface.chatId=-100",
		"--set", "telegram.surface.credentials.botToken=x",
	}
	out := helmTemplate(t, surface...)
	doc := secretDoc(out, "agentops-telegram-gateway")
	if doc == "" {
		t.Fatal("agentops-telegram-gateway must be generated on install")
	}
	if !strings.Contains(doc, "helm.sh/resource-policy: keep") {
		t.Fatalf("agentops-telegram-gateway must carry the keep policy, or the first upgrade deletes it:\n%s", doc)
	}
	if !strings.Contains(doc, "gatewayToken: ") {
		t.Fatalf("agentops-telegram-gateway must carry gatewayToken:\n%s", doc)
	}
}

// The Bot API root is configuration on the telegram bundle, and UNSET renders
// nothing: the default install must be byte-identical to the one before the
// value existed, or a render test on the router would be the only thing that
// noticed an env entry appearing on every install.
func TestTelegramAPIBaseRendersOnlyWhenSet(t *testing.T) {
	surface := []string{
		"--set", "telegram.enabled=true",
		"--set", "telegram.surface.enabled=true",
		"--set", "telegram.surface.chatId=-100",
		"--set", "telegram.surface.credentials.botToken=x",
	}
	base := helmTemplate(t, surface...)
	if strings.Contains(base, "TELEGRAM_API_BASE") {
		t.Fatalf("an unset apiBase must render no env entry")
	}
	explicitEmpty := helmTemplate(t, append(append([]string{}, surface...), "--set", "telegram.apiBase=")...)
	if telegramBundleDocs(explicitEmpty) != telegramBundleDocs(base) || telegramBundleDocs(base) == "" {
		t.Fatalf("an explicit empty apiBase must render the telegram bundle byte-identically to the default")
	}
	set := helmTemplate(t, append(append([]string{}, surface...), "--set", "telegram.apiBase=http://fake-bot-api:8081/")...)
	assertTelegramAPIBaseRendered(t, set)
	assertChannelConfigHasNoAPIBase(t, set)
}

// telegramBundleDocs isolates the telegram bundle's own rendered documents:
// generated credentials differ per render, so comparing the whole output
// would never match even when the bundle itself is byte-identical.
//
// call-auth.yaml is excluded for the same reason, one level in: its
// gatewayToken is `randAlphaNum 32` on every install-shaped render (no
// existing release for `lookup` to reuse against), so two otherwise-identical
// renders of this bundle would never compare equal while it stayed in scope.
func telegramBundleDocs(out string) string {
	var keep []string
	for _, doc := range strings.Split(out, "\n---") {
		if strings.Contains(doc, "/charts/telegram/templates/") &&
			!strings.Contains(doc, "/charts/telegram/templates/call-auth.yaml") {
			keep = append(keep, doc)
		}
	}
	return strings.Join(keep, "\n---")
}

// assertTelegramAPIBaseRendered checks the router's own env only.
// chat-ops-broker-telegram-gateway moved the bot credential (and apiBase
// override) off the Channel's Secret entirely: channel-telegram no longer
// holds a bot token, calls the gateway's POST /telegram/call instead of
// Telegram directly, and the gateway (the router, this env var) is now the
// sole place apiBase means anything.
func assertTelegramAPIBaseRendered(t *testing.T, set string) {
	t.Helper()
	needle := "- name: TELEGRAM_API_BASE\n              value: \"http://fake-bot-api:8081/\""
	if !strings.Contains(set, needle) {
		t.Errorf("a set apiBase must render %q", needle)
	}
}

// assertChannelConfigHasNoAPIBase: never a Channel.spec.config key — that
// would let a channel edit move its own token.
func assertChannelConfigHasNoAPIBase(t *testing.T, set string) {
	t.Helper()
	i := strings.Index(set, "kind: Channel")
	if i < 0 {
		return
	}
	doc := set[i:]
	if j := strings.Index(doc, "\n---"); j >= 0 {
		doc = doc[:j]
	}
	if strings.Contains(doc, "apiBase") {
		t.Fatalf("the Channel must not carry apiBase in spec.config:\n%s", doc)
	}
}

// The health surfaces beside the log: rendered from values with the stated
// defaults, each switchable, and their rules ahead of the log rules so a log
// rule's message pattern cannot capture a repair's text.
func TestHomeAssistantSourceRendersTheSurfacesWithDefaults(t *testing.T) {
	src := stripComments(haDoc(t, helmTemplate(t, haArgs()...), "SignalSource", "ha-logs"))
	for _, want := range []string{
		"surfaces:",
		"configEntries:", "states:", "setup_retry", "setup_error", "migration_error",
		"repairs:", "severities:", "critical",
		"sensors:", "deviceClasses:", "problem", "connectivity",
		"updates:",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("the source config must carry %q:\n%s", want, src)
		}
	}
	// Three on, the digest off: exactly one `enabled: false` under surfaces.
	surfaces := src[strings.Index(src, "surfaces:"):]
	if n := strings.Count(surfaces, "enabled: false"); n != 1 {
		t.Fatalf("expected the update digest alone to default off, got %d disabled surfaces:\n%s", n, surfaces)
	}
	if n := strings.Count(surfaces, "enabled: true"); n != 3 {
		t.Fatalf("expected config entries, repairs and sensors on, got %d enabled surfaces:\n%s", n, surfaces)
	}
	// EVERY surface rule comes before the first log rule — one that selects
	// on the record's message — so a message pattern cannot capture a
	// repair's text.
	rules := src[strings.Index(src, "rules:"):]
	firstMessage := strings.Index(rules, "message=~")
	if firstMessage < 0 {
		t.Fatalf("no log rule rendered:\n%s", rules)
	}
	for _, surface := range []string{"config-entry", "sensor", "repair", "update"} {
		i := strings.Index(rules, `surface="`+surface+`"`)
		if i < 0 || i > firstMessage {
			t.Fatalf("the surface=%s rule must precede the log rules:\n%s", surface, rules)
		}
	}
	// Config entries and sensors dwell (a restart churns both); repairs and
	// the digest carry a zero dwell (a standing fact and a list — a re-check
	// would find both exactly as they were).
	// toYaml sorts keys, so a rule renders `for` BEFORE `matchers`; split the
	// list into rule blocks at each item's first key rather than slicing from
	// the matcher forward, which would read the NEXT rule's dwell.
	blocks := splitRuleBlocks(rules)
	for surface, wantZero := range map[string]bool{"config-entry": false, "sensor": false, "repair": true, "update": true} {
		var rule string
		for _, b := range blocks {
			if strings.Contains(b, `surface="`+surface+`"`) {
				rule = b
				break
			}
		}
		if rule == "" {
			t.Fatalf("missing the default rule for surface=%s:\n%s", surface, rules)
		}
		zero := strings.Contains(rule, `for: "0"`)
		if zero != wantZero {
			t.Fatalf("surface=%s: zero dwell = %v, want %v:\n%s", surface, zero, wantZero, rule)
		}
	}
}

// splitRuleBlocks cuts a rendered rules list into one string per rule. A rule
// item starts at a line whose first token after `- ` is one of the rule's
// keys; a matcher entry (`- surface="…"`) carries no key and stays inside.
func splitRuleBlocks(rules string) []string {
	var blocks []string
	var cur strings.Builder
	for _, line := range strings.Split(rules, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		isItem := false
		for _, key := range []string{"for:", "matchers:", "action:", "escalateAfterObjects:"} {
			if strings.HasPrefix(trimmed, "- "+key) {
				isItem = true
				break
			}
		}
		if isItem && cur.Len() > 0 {
			blocks = append(blocks, cur.String())
			cur.Reset()
		}
		cur.WriteString(line + "\n")
	}
	if cur.Len() > 0 {
		blocks = append(blocks, cur.String())
	}
	return blocks
}

func TestHomeAssistantSurfaceCanBeSwitchedOffInValues(t *testing.T) {
	src := stripComments(haDoc(t, helmTemplate(t, haArgs(
		"--set", "home-assistant.logsAdapter.source.surfaces.sensors.enabled=false")...), "SignalSource", "ha-logs"))
	surfaces := src[strings.Index(src, "surfaces:"):]
	sensors := surfaces[strings.Index(surfaces, "sensors:"):]
	sensors = sensors[:strings.Index(sensors, "updates:")]
	if !strings.Contains(sensors, "enabled: false") {
		t.Fatalf("sensors must render disabled:\n%s", sensors)
	}
	if n := strings.Count(surfaces, "enabled: true"); n != 2 {
		t.Fatalf("switching one surface off must leave the other two on, got %d:\n%s", n, surfaces)
	}
}

// ---- telegram configSchema -------------------------------------------------

// adapterConfigSchemaDoc is the ONE shape read out of a rendered ChannelAdapter
// or SignalAdapter document — just enough to reach spec.configSchema as its own
// raw JSON, which is what `internal/wiring/domain/configschema` compiles.
type adapterConfigSchemaDoc struct {
	Spec struct {
		ConfigSchema json.RawMessage `json:"configSchema"`
	} `json:"spec"`
}

// compiledAdapterSchema renders the schema a named adapter CR actually ships,
// the same document the manager's ConfigValid condition compiles — so a
// template edit that breaks the JSON Schema is caught here, not only by an
// envtest reconcile.
func compiledAdapterSchema(t *testing.T, out, kind, name string) *configschema.Schema {
	t.Helper()
	doc := findDocByKindAndName(t, out, kind, name)
	var parsed adapterConfigSchemaDoc
	if err := yaml.Unmarshal([]byte(doc), &parsed); err != nil {
		t.Fatalf("parsing %s/%s: %v", kind, name, err)
	}
	if len(parsed.Spec.ConfigSchema) == 0 {
		t.Fatalf("%s/%s rendered no configSchema:\n%s", kind, name, doc)
	}
	s, err := configschema.Compile(parsed.Spec.ConfigSchema)
	if err != nil {
		t.Fatalf("%s/%s configSchema must compile: %v", kind, name, err)
	}
	return s
}

// A misspelled config key used to validate silently — the schema declared
// properties but never closed the object, so "aprovers" (missing a "p") would
// reach the adapter unflagged instead of reporting on ConfigValid (A8). Both
// implementations' schemas are pinned: the channel side's and the signal
// side's are two separate documents and a fix to one must not leave the other
// behind.
func TestTelegramConfigSchemaRejectsMisspelledKey(t *testing.T) {
	out := helmTemplate(t, "--set", "telegram.enabled=true")

	for _, tc := range []struct {
		kind, name    string
		conforming    string
		nearMiss      string
		misspelledKey string
	}{
		{"ChannelAdapter", "telegram",
			`{"chatId":"-100"}`,
			`{"chatId":"-100","aprovers":[123]}`,
			"aprovers"},
		{"SignalAdapter", "telegram",
			`{"chatId":"-100","channel":"k8s-ops"}`,
			`{"chatId":"-100","channel":"k8s-ops","aprovers":[123]}`,
			"aprovers"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			s := compiledAdapterSchema(t, out, tc.kind, tc.name)

			if vs := configschema.Validate(s, []byte(tc.conforming)); len(vs) != 0 {
				t.Fatalf("a conforming config must validate clean, got: %v", vs)
			}

			vs := configschema.Validate(s, []byte(tc.nearMiss))
			if len(vs) == 0 {
				t.Fatalf("%s/%s must reject an unknown key (additionalProperties: false), got no violations", tc.kind, tc.name)
			}
			if !namesKey(vs, tc.misspelledKey) {
				t.Fatalf("violation must name the misspelled key %q, got: %v", tc.misspelledKey, vs)
			}
		})
	}
}

// namesKey reports whether any violation's message mentions key.
func namesKey(vs []configschema.Violation, key string) bool {
	for _, v := range vs {
		if strings.Contains(v.Message, key) {
			return true
		}
	}
	return false
}

// STATE_BACKEND is rendered from stateStore.backend, and the manager reads
// exactly this name (cmd/manager/store.go, stateBackendEnv). The default is
// nats (nats-state-store-default D-9).
func TestStateBackendEnvIsRenderedFromTheSelector(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: STATE_BACKEND\n              value: \"nats\"") {
		t.Fatalf("manager Deployment must carry STATE_BACKEND=nats by default:\n%s", deploy)
	}
}

// `--set stateStore=null` removes the whole block; the guard and the env line
// fall back to the nats default rather than failing on a nil pointer.
func TestStateStoreNullFallsBackToTheKubeDefault(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t, "--set", "stateStore=null"), "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: STATE_BACKEND\n              value: \"nats\"") {
		t.Fatalf("a null stateStore must render STATE_BACKEND=nats:\n%s", deploy)
	}
}

// `nats` (nats-state-store-default) is the one backend bundle in
// agentops.stateStoreBackends today, so this only reaches the unknown-backend
// refusal. The hand-set-contradiction refusals are TestStateStoreGuardRefusesAHandSetContradiction.
func TestStateStoreGuard(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "stateStore.backend=nope")
	for _, w := range []string{"stateStore.backend=\"nope\"", "not a known state backend"} {
		if !strings.Contains(msg, w) {
			t.Errorf("failure must contain %q:\n%s", w, msg)
		}
	}
	// The default passes.
	helmTemplate(t)
}

// nats-state-store-default D-9: a bundle's `enabled` carries no literal
// default, so "left alone" and "explicitly agrees with the selector" render
// identically — only a HAND-SET value that contradicts the selector fails.
func TestStateStoreGuardRefusesAHandSetContradiction(t *testing.T) {
	if msg := helmTemplateErr(t, "--set", "stateStore.backend=kube", "--set", "nats.enabled=true"); !strings.Contains(msg, `stateStore.backend="kube" conflicts with nats.enabled=true`) {
		t.Fatalf("kube selected with nats.enabled hand-set true must fail naming both:\n%s", msg)
	}
	if msg := helmTemplateErr(t, "--set", "nats.enabled=false"); !strings.Contains(msg, `stateStore.backend="nats" conflicts with nats.enabled=false`) {
		t.Fatalf("nats selected (the default) with nats.enabled hand-set false must fail naming both:\n%s", msg)
	}
	// Agreeing with the selector, by hand, renders cleanly either way.
	helmTemplate(t, "--set", "nats.enabled=true")
	helmTemplate(t, "--set", "stateStore.backend=kube", "--set", "nats.enabled=false")
}

// ---- the nats bundle ---------------------------------------------------

// The default install's state store: a 3-replica StatefulSet, both
// Services, a PodDisruptionBudget and the generated credential — every
// object nats.yaml's one gate owns, together.
func TestNatsBundleRendersByDefault(t *testing.T) {
	out := helmTemplate(t)
	sts := findDocByKindAndMetaName(out, "StatefulSet", "agentops-nats")
	if sts == "" {
		t.Fatal("agentops-nats StatefulSet not rendered by default")
	}
	if !strings.Contains(sts, "replicas: 3") {
		t.Fatalf("default install must run 3 replicas:\n%s", sts)
	}
	if !strings.Contains(sts, "serviceName: agentops-nats-headless") {
		t.Fatalf("StatefulSet must bind the headless Service:\n%s", sts)
	}
	// nats-server exits 1 ("jetstream cluster requires `server_name` to be
	// set") without a per-replica name; the pod name is the stable one.
	if !strings.Contains(sts, "--server_name") || !strings.Contains(sts, "$(POD_NAME)") ||
		!strings.Contains(sts, "fieldPath: metadata.name") {
		t.Fatalf("every replica must start with --server_name set from its own pod name:\n%s", sts)
	}
	for _, name := range []string{"agentops-nats-headless", "agentops-nats-client"} {
		if findDocByKindAndMetaName(out, "Service", name) == "" {
			t.Fatalf("Service %s not rendered", name)
		}
	}
	if findDocByKindAndMetaName(out, "PodDisruptionBudget", "agentops-nats") == "" {
		t.Fatal("PodDisruptionBudget not rendered")
	}
	if secretDoc(out, "agentops-nats-credentials") == "" {
		t.Fatal("agentops-nats-credentials Secret not generated on install")
	}
	// Liveness must not fail with quorum: the full health check does, and a
	// restart of the one server still up would lengthen a survivable outage.
	if !strings.Contains(sts, "/healthz?js-enabled-only=true") {
		t.Fatalf("the liveness probe must check only that JetStream is enabled:\n%s", sts)
	}
	// An uninstall keeps the volumes: the StatefulSet must not ask Kubernetes
	// to delete its claims, which is what the default (retain) policy avoids.
	if strings.Contains(sts, "persistentVolumeClaimRetentionPolicy") {
		t.Fatalf("the state StatefulSet must keep its claims on delete and scale-down:\n%s", sts)
	}
	// kube renders none of it.
	outKube := helmTemplate(t, "--set", "stateStore.backend=kube")
	for _, kind := range []string{"StatefulSet", "PodDisruptionBudget"} {
		if findDocByKindAndMetaName(outKube, kind, "agentops-nats") != "" {
			t.Fatalf("stateStore.backend=kube must render no %s named agentops-nats", kind)
		}
	}
	if secretDoc(outKube, "agentops-nats-credentials") != "" {
		t.Fatal("stateStore.backend=kube must generate no nats credential")
	}
}

// nats.replicas is the pod count and may exceed three, while the copies per
// stream stay at nats.storageReplicas. Outside demo mode fewer than three pods
// is refused, and so is more copies than pods.
func TestNatsReplicaCountIsConfigurable(t *testing.T) {
	out := helmTemplate(t, "--set", "nats.replicas=5")
	sts := findDocByKindAndMetaName(out, "StatefulSet", "agentops-nats")
	if !strings.Contains(sts, "replicas: 5") {
		t.Fatalf("nats.replicas=5 must render replicas: 5:\n%s", sts)
	}
	if !strings.Contains(out, "name: NATS_REPLICAS\n              value: \"3\"") {
		t.Fatal("five pods must still keep three copies of each stream")
	}
	if msg := helmTemplateErr(t, "--set", "nats.replicas=1"); !strings.Contains(msg, "at least 3 pods") {
		t.Fatalf("one pod outside demo mode must be refused: %s", msg)
	}
	if msg := helmTemplateErr(t, "--set", "global.demo.enabled=true", "--set", "nats.storageReplicas=3"); !strings.Contains(msg, "exceeds nats.replicas") {
		t.Fatalf("more copies than pods must be refused: %s", msg)
	}
}

// The nats credential (Secret agentops-nats-credentials) follows the same
// explicit → existingSecret → generate-on-install-only rule every other
// chart-generated credential does (chart-managed-secrets).
func TestNatsCredentialPrecedence(t *testing.T) {
	explicit := secretDoc(helmTemplate(t, "--set", "nats.auth.user=pinned-user", "--set", "nats.auth.password=pinned-pass"), "agentops-nats-credentials")
	if explicit == "" {
		t.Fatal("agentops-nats-credentials not rendered")
	}
	if want := "user: " + base64.StdEncoding.EncodeToString([]byte("pinned-user")); !strings.Contains(explicit, want) {
		t.Fatalf("explicit nats.auth.user must be rendered:\n%s", explicit)
	}
	if want := "password: " + base64.StdEncoding.EncodeToString([]byte("pinned-pass")); !strings.Contains(explicit, want) {
		t.Fatalf("explicit nats.auth.password must be rendered:\n%s", explicit)
	}

	out := helmTemplate(t, "--set", "nats.auth.existingSecret=my-nats-secret")
	if secretDoc(out, "agentops-nats-credentials") != "" {
		t.Fatal("no Secret may be generated when an existing one is supplied")
	}

	install := secretDoc(helmTemplate(t), "agentops-nats-credentials")
	if install == "" {
		t.Fatal("the default credential must be generated on install")
	}
	if !strings.Contains(install, "helm.sh/resource-policy: keep") {
		t.Fatalf("the generated credential must carry the keep policy:\n%s", install)
	}

	if doc := secretDoc(helmTemplate(t, "--is-upgrade"), "agentops-nats-credentials"); doc != "" {
		t.Fatalf("a cluster-less upgrade with no explicit value must mint no credential, got:\n%s", doc)
	}
	if secretDoc(helmTemplate(t, "--is-upgrade", "--set", "nats.auth.password=rotated"), "agentops-nats-credentials") == "" {
		t.Fatal("an explicit value must still render on upgrade")
	}
}

// The manager never reads the nats credential's Secret itself
// (invariants.md: "Manager reads NO secrets") — NATS_USER/NATS_PASSWORD
// reach it only via valueFrom, following nats.auth.secretName/existingSecret
// exactly as STATE_READ_TOKEN follows stateReadAuth's.
func TestNatsEnvWiresToItsOwnSecret(t *testing.T) {
	wantRef := func(secret, key string) string {
		return "name: NATS_" + strings.ToUpper(key) + "\n              valueFrom:\n                secretKeyRef:\n                  name: " + secret + "\n                  key: " + key
	}
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	if deploy == "" {
		t.Fatal("manager Deployment not rendered")
	}
	if !strings.Contains(deploy, "name: NATS_URL\n              value: \"nats://agentops-nats-client.") {
		t.Fatalf("NATS_URL must be a plain value naming the client Service:\n%s", deploy)
	}
	if !strings.Contains(deploy, wantRef("agentops-nats-credentials", "user")) || !strings.Contains(deploy, wantRef("agentops-nats-credentials", "password")) {
		t.Fatalf("NATS_USER/NATS_PASSWORD must wire to the default Secret's keys:\n%s", deploy)
	}

	existing := findDocByKindAndMetaName(helmTemplate(t, "--set", "nats.auth.existingSecret=my-nats-secret"), "Deployment", "agentops-manager")
	if !strings.Contains(existing, wantRef("my-nats-secret", "user")) {
		t.Fatalf("NATS_USER/NATS_PASSWORD must follow nats.auth.existingSecret:\n%s", existing)
	}

	// kube renders neither the variables nor the credential.
	kubeDeploy := findDocByKindAndMetaName(helmTemplate(t, "--set", "stateStore.backend=kube"), "Deployment", "agentops-manager")
	for _, name := range []string{"NATS_URL", "NATS_USER", "NATS_PASSWORD"} {
		if strings.Contains(kubeDeploy, "name: "+name+"\n") {
			t.Fatalf("stateStore.backend=kube must render no %s:\n%s", name, kubeDeploy)
		}
	}
}

// ---- the command bus (design async-command-bus D-1/D-13) --------------
//
// INDEPENDENT of stateStore.backend above: COMMANDBUS_BACKEND is its own
// selector, cmd/manager/command.go reads its own COMMANDBUS_NATS_* trio,
// and its bundle is a renamed sibling of chart/charts/nats/ (task 8.1 —
// that subchart's own object names are hardcoded literals, so a second
// instance under an alias would collide on every one of them), never that
// subchart rendered twice.

// COMMANDBUS_BACKEND is rendered from commandBus.backend, and the manager
// reads exactly this name (cmd/manager/command.go, commandBusBackendEnv).
// The default is nats (design D-13).
func TestCommandBusBackendEnvIsRenderedFromTheSelector(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: COMMANDBUS_BACKEND\n              value: \"nats\"") {
		t.Fatalf("manager Deployment must carry COMMANDBUS_BACKEND=nats by default:\n%s", deploy)
	}
	// Never the state store's own variable names (design D-1: "it never
	// reads NATS_*") — a shared name would let the two backends collide.
	if !strings.Contains(deploy, "name: NATS_URL\n") {
		t.Fatalf("the state store's own NATS_URL must still render independently:\n%s", deploy)
	}
}

// commandBus.backend=memory keeps every task in one process's heap and
// renders no bundle at all — the StatefulSet, both Services, the PDB, the
// NetworkPolicy and the generated credential all belong to the nats path
// alone.
func TestCommandBusMemoryBackendRendersNoBundle(t *testing.T) {
	out := helmTemplate(t, "--set", "commandBus.backend=memory", "--set", "replicas=1")
	for _, kind := range []string{"StatefulSet", "PodDisruptionBudget"} {
		if findDocByKindAndMetaName(out, kind, "agentops-commandbus") != "" {
			t.Fatalf("commandBus.backend=memory must render no %s named agentops-commandbus", kind)
		}
	}
	for _, name := range []string{"agentops-commandbus-headless", "agentops-commandbus-client"} {
		if findDocByKindAndMetaName(out, "Service", name) != "" {
			t.Fatalf("commandBus.backend=memory must render no Service %s", name)
		}
	}
	if secretDoc(out, "agentops-commandbus-credentials") != "" {
		t.Fatal("commandBus.backend=memory must generate no command bus credential")
	}
	deploy := findDocByKindAndMetaName(out, "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: COMMANDBUS_BACKEND\n              value: \"memory\"") {
		t.Fatalf("manager Deployment must carry COMMANDBUS_BACKEND=memory:\n%s", deploy)
	}
	for _, name := range []string{"COMMANDBUS_NATS_URL", "COMMANDBUS_NATS_USER", "COMMANDBUS_NATS_PASSWORD"} {
		if strings.Contains(deploy, "name: "+name+"\n") {
			t.Fatalf("commandBus.backend=memory must render no %s:\n%s", name, deploy)
		}
	}
}

// design D-13: `memory` is refused with more than one manager replica —
// the chart's own guard mirrors the manager's own runtime refusal
// (cmd/manager/command.go, commandBusBackendFromEnv) as a faster,
// cluster-less failure. The chart's own default replicas is 2, so the
// bare selector already triggers it.
func TestCommandBusGuardRefusesMemoryAboveOneReplica(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "commandBus.backend=memory")
	for _, w := range []string{"commandBus.backend=memory", "replicas=2"} {
		if !strings.Contains(msg, w) {
			t.Errorf("failure must contain %q:\n%s", w, msg)
		}
	}
	// One replica passes.
	helmTemplate(t, "--set", "commandBus.backend=memory", "--set", "replicas=1")
}

// An unknown commandBus.backend fails naming the value, same shape as
// agentops.stateStoreGuard's own unknown-backend refusal.
func TestCommandBusGuardRefusesAnUnknownBackend(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "commandBus.backend=nope")
	for _, w := range []string{`commandBus.backend="nope"`, "not a known command bus backend"} {
		if !strings.Contains(msg, w) {
			t.Errorf("failure must contain %q:\n%s", w, msg)
		}
	}
}

// design D-13: nats requires EXACTLY ONE of a rendered bundle or
// commandBus.nats.url. Left alone, a url opts out of the bundle on its
// own (no contradiction) — only an EXPLICIT commandBus.nats.enabled that
// disagrees with the url's presence fails.
func TestCommandBusGuardRefusesExactlyOneOfBundleOrURL(t *testing.T) {
	// Both at once: url set AND the bundle hand-enabled.
	msg := helmTemplateErr(t, "--set", "commandBus.nats.url=nats://external:4222", "--set", "commandBus.nats.enabled=true",
		"--set", "commandBus.nats.auth.user=u", "--set", "commandBus.nats.auth.password=p")
	for _, w := range []string{"commandBus.nats.url=\"nats://external:4222\"", "commandBus.nats.enabled=true", "exactly one of a rendered bundle or commandBus.nats.url"} {
		if !strings.Contains(msg, w) {
			t.Errorf("both-set failure must contain %q:\n%s", w, msg)
		}
	}
	// Neither: no url AND the bundle hand-disabled.
	msg = helmTemplateErr(t, "--set", "commandBus.nats.enabled=false")
	for _, w := range []string{"commandBus.nats.enabled=false", "commandBus.nats.url is empty", "exactly one of a rendered bundle or commandBus.nats.url"} {
		if !strings.Contains(msg, w) {
			t.Errorf("neither-set failure must contain %q:\n%s", w, msg)
		}
	}
	// Left alone, a url opts out of the bundle automatically — no
	// contradiction, as long as it carries its own credential.
	helmTemplate(t, "--set", "commandBus.nats.url=nats://external:4222",
		"--set", "commandBus.nats.auth.user=u", "--set", "commandBus.nats.auth.password=p")
}

// design D-13: "a URL needs its own credential".
func TestCommandBusGuardRefusesAURLWithNoCredential(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "commandBus.nats.url=nats://external:4222")
	for _, w := range []string{"commandBus.nats.url=\"nats://external:4222\"", "needs its own credential"} {
		if !strings.Contains(msg, w) {
			t.Errorf("failure must contain %q:\n%s", w, msg)
		}
	}
	// An existingSecret satisfies it with no explicit user/password.
	helmTemplate(t, "--set", "commandBus.nats.url=nats://external:4222", "--set", "commandBus.nats.auth.existingSecret=my-bus-secret")
}

// The default install's command bus bundle: a 3-replica StatefulSet, both
// Services, a PodDisruptionBudget and the generated credential — every
// object templates/command.yaml's own gate owns, together. Distinct
// object names from the state-store nats bundle throughout (task 8.1).
func TestCommandBusSharesTheStateStoreNatsByDefault(t *testing.T) {
	out := helmTemplate(t)
	for _, kind := range []string{"StatefulSet", "PodDisruptionBudget"} {
		if findDocByKindAndMetaName(out, kind, "agentops-commandbus") != "" {
			t.Fatalf("the default must render no %s named agentops-commandbus: the bus shares the state store's nats", kind)
		}
	}
	if secretDoc(out, "agentops-commandbus-credentials") != "" {
		t.Fatal("the default must mint no second credential")
	}
	if findDocByKindAndMetaName(out, "StatefulSet", "agentops-nats") == "" {
		t.Fatal("the state-store nats bundle must render: the command bus rides it")
	}
	deploy := findDocByKindAndMetaName(out, "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: COMMANDBUS_NATS_URL\n              value: \"nats://agentops-nats-client.") {
		t.Fatalf("COMMANDBUS_NATS_URL must name the state store's client Service:\n%s", deploy)
	}
	for _, key := range []string{"user", "password"} {
		want := "name: COMMANDBUS_NATS_" + strings.ToUpper(key) + "\n              valueFrom:\n                secretKeyRef:\n                  name: agentops-nats-credentials\n                  key: " + key
		if !strings.Contains(deploy, want) {
			t.Fatalf("COMMANDBUS_NATS_%s must read the state store's credential:\n%s", strings.ToUpper(key), deploy)
		}
	}
}

// Demo mode needs nothing extra: it renders the one state-store server, and
// the command bus rides it.
func TestCommandBusDemoModeRendersOneNatsServer(t *testing.T) {
	out := helmTemplate(t, "--set", "global.demo.enabled=true")
	if findDocByKindAndMetaName(out, "StatefulSet", "agentops-commandbus") != "" {
		t.Fatal("demo mode must not render a second NATS StatefulSet")
	}
	deploy := findDocByKindAndMetaName(out, "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: COMMANDBUS_NATS_URL\n              value: \"nats://agentops-nats-client.") {
		t.Fatalf("demo mode's command bus must use the state store's NATS:\n%s", deploy)
	}
}

// commandBus.nats.enabled: true opts out of sharing for a dedicated server.
func TestCommandBusBundleRendersWhenOptedIn(t *testing.T) {
	out := helmTemplate(t, "--set", "commandBus.nats.enabled=true")
	sts := findDocByKindAndMetaName(out, "StatefulSet", "agentops-commandbus")
	if sts == "" {
		t.Fatal("agentops-commandbus StatefulSet not rendered when opted in")
	}
	if !strings.Contains(sts, "replicas: 3") {
		t.Fatalf("default install must run 3 replicas:\n%s", sts)
	}
	if !strings.Contains(sts, "serviceName: agentops-commandbus-headless") {
		t.Fatalf("StatefulSet must bind the headless Service:\n%s", sts)
	}
	for _, name := range []string{"agentops-commandbus-headless", "agentops-commandbus-client"} {
		if findDocByKindAndMetaName(out, "Service", name) == "" {
			t.Fatalf("Service %s not rendered", name)
		}
	}
	if findDocByKindAndMetaName(out, "PodDisruptionBudget", "agentops-commandbus") == "" {
		t.Fatal("PodDisruptionBudget not rendered")
	}
	if secretDoc(out, "agentops-commandbus-credentials") == "" {
		t.Fatal("agentops-commandbus-credentials Secret not generated on install")
	}
	// Both bundles exist side by side, never colliding on a shared object.
	if findDocByKindAndMetaName(out, "StatefulSet", "agentops-nats") == "" {
		t.Fatal("the state-store nats bundle must still render alongside the command bus bundle")
	}
}

// The manager never reads the command bus credential's Secret itself
// (invariants.md: "Manager reads NO secrets") — COMMANDBUS_NATS_USER/
// COMMANDBUS_NATS_PASSWORD reach it only via valueFrom, following
// commandBus.nats.auth.secretName/existingSecret.
func TestCommandBusEnvWiresToItsOwnSecret(t *testing.T) {
	wantRef := func(secret, key string) string {
		return "name: COMMANDBUS_NATS_" + strings.ToUpper(key) + "\n              valueFrom:\n                secretKeyRef:\n                  name: " + secret + "\n                  key: " + key
	}
	deploy := findDocByKindAndMetaName(helmTemplate(t, "--set", "commandBus.nats.enabled=true"), "Deployment", "agentops-manager")
	if deploy == "" {
		t.Fatal("manager Deployment not rendered")
	}
	if !strings.Contains(deploy, "name: COMMANDBUS_NATS_URL\n              value: \"nats://agentops-commandbus-client.") {
		t.Fatalf("COMMANDBUS_NATS_URL must be a plain value naming the bundle's client Service by default:\n%s", deploy)
	}
	if !strings.Contains(deploy, wantRef("agentops-commandbus-credentials", "user")) || !strings.Contains(deploy, wantRef("agentops-commandbus-credentials", "password")) {
		t.Fatalf("COMMANDBUS_NATS_USER/COMMANDBUS_NATS_PASSWORD must wire to the default Secret's keys:\n%s", deploy)
	}

	// An external URL: the bundle renders nothing, and the manager points
	// at the URL instead, still only via its own credential's Secret.
	out := helmTemplate(t, "--set", "commandBus.nats.url=nats://external:4222",
		"--set", "commandBus.nats.auth.existingSecret=my-bus-secret")
	for _, kind := range []string{"StatefulSet", "PodDisruptionBudget"} {
		if findDocByKindAndMetaName(out, kind, "agentops-commandbus") != "" {
			t.Fatalf("a URL-selected command bus must render no %s named agentops-commandbus", kind)
		}
	}
	extDeploy := findDocByKindAndMetaName(out, "Deployment", "agentops-manager")
	if !strings.Contains(extDeploy, "name: COMMANDBUS_NATS_URL\n              value: \"nats://external:4222\"") {
		t.Fatalf("COMMANDBUS_NATS_URL must follow the explicit URL once the bundle is off:\n%s", extDeploy)
	}
	if !strings.Contains(extDeploy, wantRef("my-bus-secret", "user")) {
		t.Fatalf("COMMANDBUS_NATS_USER/COMMANDBUS_NATS_PASSWORD must follow commandBus.nats.auth.existingSecret:\n%s", extDeploy)
	}
}

// TestCommandBusCredentialPrecedence mirrors TestNatsCredentialPrecedence
// exactly, over commandBus.nats.auth.* and agentops-commandbus-credentials
// (section 8's own "command.credential" helper, task 8.1's renamed
// sibling of the state store's "nats.credential") — section 10's own named
// gap (section 8's hand-back: spot-checked by hand via `helm template`, never
// turned into a committed test). Same four facts, same order: explicit wins
// over an existing Secret's value, which wins over generation; generation
// happens on install only; a cluster-less upgrade with neither fails loudly;
// an explicit value still renders on upgrade.
func TestCommandBusCredentialPrecedence(t *testing.T) {
	explicit := secretDoc(helmTemplate(t, "--set", "commandBus.nats.enabled=true", "--set", "commandBus.nats.auth.user=pinned-user", "--set", "commandBus.nats.auth.password=pinned-pass"),
		"agentops-commandbus-credentials")
	if explicit == "" {
		t.Fatal("agentops-commandbus-credentials not rendered")
	}
	if want := "user: " + base64.StdEncoding.EncodeToString([]byte("pinned-user")); !strings.Contains(explicit, want) {
		t.Fatalf("explicit commandBus.nats.auth.user must be rendered:\n%s", explicit)
	}
	if want := "password: " + base64.StdEncoding.EncodeToString([]byte("pinned-pass")); !strings.Contains(explicit, want) {
		t.Fatalf("explicit commandBus.nats.auth.password must be rendered:\n%s", explicit)
	}

	out := helmTemplate(t, "--set", "commandBus.nats.enabled=true", "--set", "commandBus.nats.auth.existingSecret=my-commandbus-secret")
	if secretDoc(out, "agentops-commandbus-credentials") != "" {
		t.Fatal("no Secret may be generated when an existing one is supplied")
	}

	install := secretDoc(helmTemplate(t, "--set", "commandBus.nats.enabled=true"), "agentops-commandbus-credentials")
	if install == "" {
		t.Fatal("the default credential must be generated on install")
	}
	if !strings.Contains(install, "helm.sh/resource-policy: keep") {
		t.Fatalf("the generated credential must carry the keep policy:\n%s", install)
	}

	if doc := secretDoc(helmTemplate(t, "--set", "commandBus.nats.enabled=true", "--is-upgrade"), "agentops-commandbus-credentials"); doc != "" {
		t.Fatalf("a cluster-less upgrade with no explicit value must mint no credential, got:\n%s", doc)
	}
	if secretDoc(helmTemplate(t, "--set", "commandBus.nats.enabled=true", "--is-upgrade", "--set", "commandBus.nats.auth.password=rotated"), "agentops-commandbus-credentials") == "" {
		t.Fatal("an explicit value must still render on upgrade")
	}
}

// COMMANDBUS_CONSUMER_CONCURRENCY sizes every consumer.Pool the manager
// runs (cmd/manager/command.go, commandBusConsumerConcurrencyEnv) —
// rendered regardless of backend, unlike the COMMANDBUS_NATS_* trio.
func TestCommandBusConsumerConcurrencyIsRenderedRegardlessOfBackend(t *testing.T) {
	for _, backend := range []string{"nats", "memory"} {
		args := []string{"--set", "commandBus.backend=" + backend}
		if backend == "memory" {
			args = append(args, "--set", "replicas=1")
		}
		deploy := findDocByKindAndMetaName(helmTemplate(t, args...), "Deployment", "agentops-manager")
		if !strings.Contains(deploy, "name: COMMANDBUS_CONSUMER_CONCURRENCY\n              value: \"4\"") {
			t.Fatalf("backend=%s must still carry COMMANDBUS_CONSUMER_CONCURRENCY=4:\n%s", backend, deploy)
		}
	}
}

// design D-13: the manager's own startup refusal of memory above one
// replica reads MANAGER_REPLICAS from the SAME value that already sets
// this Deployment's own spec.replicas — never a second, independently
// settable number.
func TestManagerReplicasEnvMatchesSpecReplicas(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t, "--set", "replicas=3", "--set", "commandBus.backend=nats"), "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "replicas: 3") {
		t.Fatalf("spec.replicas must be 3:\n%s", deploy)
	}
	if !strings.Contains(deploy, "name: MANAGER_REPLICAS\n              value: \"3\"") {
		t.Fatalf("MANAGER_REPLICAS must match spec.replicas:\n%s", deploy)
	}
}

// A NATS volume claim template carries its storage class beside `resources`
// (the StatefulSet spec's own field), never under it: nested there the API
// server drops it as an unknown field and every upgrade then fails on a
// forbidden volumeClaimTemplates change.
func TestNatsVolumeClaimTemplatesPlaceStorageClassOnTheSpec(t *testing.T) {
	out := helmTemplate(t, "--set", "nats.persistence.storageClassName=longhorn",
		"--set", "commandBus.nats.enabled=true", "--set", "commandBus.nats.persistence.storageClassName=longhorn-fast")
	for name, class := range map[string]string{"agentops-nats": "longhorn", "agentops-commandbus": "longhorn-fast"} {
		sts := findDocByKindAndMetaName(out, "StatefulSet", name)
		want := "            storage: \"10Gi\"      \n        storageClassName: \"" + class + "\""
		if !strings.Contains(sts, want) {
			t.Fatalf("%s: storageClassName must sit at the spec's own indent, beside resources:\n%s", name, sts)
		}
	}
}

// The command bus's channel delivery knobs render on the manager Deployment
// from commandBus.channelReceiptAdapters and commandBus.deliveryTtl. The
// defaults equal the manager's own built-ins, so nothing changes behaviour.
func TestCommandBusChannelDeliveryEnvDefaults(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t), "Deployment", "agentops-manager")
	for name, want := range map[string]string{
		"CHANNEL_RECEIPT_ADAPTERS":                 "console",
		"CHANNEL_DELIVERY_TTL_STABLE":              "10m",
		"CHANNEL_DELIVERY_TTL_EPHEMERAL":           "2m",
		"CHANNEL_DELIVERY_TTL_TOPIC":               "5m",
		"CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION": "5m",
	} {
		if !strings.Contains(deploy, "name: "+name+"\n              value: \""+want+"\"") {
			t.Fatalf("manager Deployment must carry %s=%q by default:\n%s", name, want, deploy)
		}
	}
	if strings.Contains(deploy, "CHANNEL_FEED") {
		t.Fatalf("no CHANNEL_FEED_* variable may render:\n%s", deploy)
	}
}

func TestCommandBusChannelDeliveryEnvOverrides(t *testing.T) {
	deploy := findDocByKindAndMetaName(helmTemplate(t,
		"--set", "commandBus.channelReceiptAdapters={console,wall}",
		"--set", "commandBus.deliveryTtl.stable=30m",
		"--set", "commandBus.deliveryTtl.deleteConversation=90s",
	), "Deployment", "agentops-manager")
	for name, want := range map[string]string{
		"CHANNEL_RECEIPT_ADAPTERS":                 "console,wall",
		"CHANNEL_DELIVERY_TTL_STABLE":              "30m",
		"CHANNEL_DELIVERY_TTL_EPHEMERAL":           "2m",
		"CHANNEL_DELIVERY_TTL_TOPIC":               "5m",
		"CHANNEL_DELIVERY_TTL_DELETE_CONVERSATION": "90s",
	} {
		if !strings.Contains(deploy, "name: "+name+"\n              value: \""+want+"\"") {
			t.Fatalf("manager Deployment must carry %s=%q:\n%s", name, want, deploy)
		}
	}
}

// An empty list is an explicitly empty value (the manager reads a set-but-empty
// variable as "no receipt adapters", an unset one as its default), and the
// shared-NATS default still renders untouched.
func TestCommandBusEmptyReceiptListRendersExplicitlyEmpty(t *testing.T) {
	out := helmTemplate(t, "--set", "commandBus.channelReceiptAdapters={}")
	deploy := findDocByKindAndMetaName(out, "Deployment", "agentops-manager")
	if !strings.Contains(deploy, "name: CHANNEL_RECEIPT_ADAPTERS\n              value: \"\"") {
		t.Fatalf("an empty list must render CHANNEL_RECEIPT_ADAPTERS as an explicit empty string:\n%s", deploy)
	}
	if !strings.Contains(deploy, "name: COMMANDBUS_BACKEND\n              value: \"nats\"") {
		t.Fatalf("the command bus backend default must be unchanged:\n%s", deploy)
	}
}

// The model limits reach each runtime that has a setting for them: the bundle's
// own value over the release-wide default, and unset keeps today's behaviour.
func TestModelLimitsReachPiAndOllamaEnv(t *testing.T) {
	pi := []string{"--set", "pi.enabled=true", "--set", "pi.provider=anthropic", "--set", "pi.model=m"}
	shipped := findDocByKindAndMetaName(helmTemplate(t, pi...), "AgentRuntime", "pi")
	for _, want := range []string{"name: PI_CONTEXT_WINDOW\n      value: \"400000\"\n", "name: PI_MAX_TOKENS\n      value: \"128000\"\n"} {
		if !strings.Contains(shipped, want) {
			t.Errorf("the shipped limits must be defined, lacks %q:\n%s", want, shipped)
		}
	}
	unset := findDocByKindAndMetaName(helmTemplate(t, append(pi, "--set", "pi.contextWindow=0", "--set", "pi.maxOutputTokens=0")...), "AgentRuntime", "pi")
	if strings.Contains(unset, "PI_CONTEXT_WINDOW") || strings.Contains(unset, "PI_MAX_TOKENS") {
		t.Errorf("0 must render no env:\n%s", unset)
	}
	def := findDocByKindAndMetaName(helmTemplate(t, append(pi,
		"--set", "pi.contextWindow=0", "--set", "pi.maxOutputTokens=0",
		"--set", "global.agentops.runtimeDefaults.contextWindow=1000000",
		"--set", "global.agentops.runtimeDefaults.maxOutputTokens=64000")...), "AgentRuntime", "pi")
	for _, want := range []string{"name: PI_CONTEXT_WINDOW\n      value: \"1000000\"\n", "name: PI_MAX_TOKENS\n      value: \"64000\"\n"} {
		if !strings.Contains(def, want) {
			t.Errorf("the release default must reach pi, lacks %q:\n%s", want, def)
		}
	}
	own := findDocByKindAndMetaName(helmTemplate(t, append(pi,
		"--set", "global.agentops.runtimeDefaults.contextWindow=500000",
		"--set", "pi.contextWindow=200000")...), "AgentRuntime", "pi")
	if !strings.Contains(own, "name: PI_CONTEXT_WINDOW\n      value: \"200000\"\n") {
		t.Errorf("the bundle's value must win:\n%s", own)
	}
	if strings.Contains(own, "contextWindow:") {
		t.Errorf("a limit is a chart value, never an AgentRuntime field:\n%s", own)
	}
	ol := []string{"--set", "ollama.enabled=true", "--set", "ollama.endpoint=http://o:11434"}
	o := findDocByKindAndMetaName(helmTemplate(t, append(ol,
		"--set", "ollama.contextWindow=32768",
		"--set", "ollama.maxOutputTokens=2048")...), "AgentRuntime", "ollama")
	// OLLAMA_NUM_PREDICT carries no trailing newline: it is the last line of
	// the doc, and splitDocs's "\n---\n" separator consumes it under Helm 3.
	for _, want := range []string{"name: OLLAMA_NUM_CTX\n      value: \"32768\"\n", "name: OLLAMA_NUM_PREDICT\n      value: \"2048\""} {
		if !strings.Contains(o, want) {
			t.Errorf("ollama lacks %q:\n%s", want, o)
		}
	}
	both := findDocByKindAndMetaName(helmTemplate(t, append(ol, "--set", "ollama.numCtx=16384", "--set", "ollama.contextWindow=32768")...), "AgentRuntime", "ollama")
	if !strings.Contains(both, "name: OLLAMA_NUM_CTX\n      value: \"16384\"\n") {
		t.Errorf("numCtx must win over contextWindow:\n%s", both)
	}
}

// A runtime whose vendor offers no setting refuses the value rather than
// accepting it silently.
func TestModelLimitsRefusedWhereTheVendorHasNoSetting(t *testing.T) {
	got := helmTemplateErr(t, "--set", "claude.contextWindow=200000")
	if !strings.Contains(got, "claude.contextWindow") {
		t.Errorf("want a refusal naming claude.contextWindow, got:\n%s", got)
	}
}

// ---- entity icons (entity-icons, D-8) --------------------------------------

// The eleven authored kinds a chart template may render spec.icon on
// (Conversation and Signal carry no field — they are never chart-rendered).
var iconAuthoredKinds = map[string]bool{
	"Pipeline": true, "Coordinator": true, "AgentCapability": true,
	"AgentProfile": true, "AgentRuntime": true, "Channel": true,
	"ChannelAdapter": true, "SignalSource": true, "SignalAdapter": true,
	"MCPToolset": true, "MCPConfig": true,
}

// The closed built-in set (docs/concepts.md's "The built-in set" table,
// itself a checked copy of platform/console/ui/src/icons/builtin.ts). A
// chart-rendered object's default is always one of these, never a fetched
// set, a URL or an emoji (design D-8) — only an adopter's own override may
// use another form.
var iconKindDefaultNames = map[string]bool{
	"pipeline": true, "coordinator": true, "agent-capability": true,
	"agent-profile": true, "agent-runtime": true, "channel": true,
	"channel-adapter": true, "signal-source": true, "signal-adapter": true,
	"signal": true, "conversation": true, "mcp-toolset": true, "mcp-config": true,
}

var iconBuiltinNames = map[string]bool{
	"kubernetes": true, "observe": true, "operate": true, "alert": true,
	"home": true, "chat": true, "user": true, "agent": true, "system": true,
	"workload": true,
	"schedule": true, "webhook": true, "events": true, "send": true,
	"pulse": true, "search": true, "terminal": true, "tools": true,
	// Chart object identities (entity-icons D-8) — one per chart-rendered
	// object that would otherwise share an icon with another, or sit on its
	// kind default.
	"agentops-edit": true, "agentops-observe": true, "alert-investigate": true,
	"alert-investigator-profile": true, "alert-source": true, "alertmanager": true,
	"claude-runtime": true, "cluster-events": true, "console-adapter": true,
	"console-channel": true, "console-signal": true, "console-source": true,
	"coordinate-config": true, "coordinator-profile": true, "coordinator-root": true,
	"default-runtime": true, "ha-actions": true, "ha-admin-api": true,
	"ha-admin-toolset": true, "ha-api": true, "ha-control": true, "ha-logs": true,
	"ha-observability": true, "ha-operator": true, "ha-ops": true, "ha-user": true,
	"home-assistant-signal": true, "k8s-admin-toolset": true, "k8s-api": true,
	"k8s-engineer": true, "k8s-events": true, "k8s-observability": true,
	"k8s-observe": true, "k8s-operate": true, "k8s-observe-pipeline": true,
	"pi-runtime": true, "prometheus-api": true, "prometheus-observability": true,
	"pulse-admin-toolset": true, "pulse-observability": true,
	"pulse-observer-capability": true, "pulse-observer-mcp": true,
	"pulse-observer-profile": true, "pulse-operator-capability": true,
	"pulse-operator-mcp": true, "pulse-operator-profile": true, "pulse-signal": true,
	"pulse-alerts": true, "reaper-capability": true, "reaper-cron": true,
	"reaper-profile": true, "reaper-sweep": true, "telegram-adapter": true,
	"telegram-channel": true, "telegram-signal": true, "telegram-source": true,
}

func init() {
	for name := range iconKindDefaultNames {
		iconBuiltinNames[name] = true
	}
}

type iconObjectDoc struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Icon string `json:"icon"`
	} `json:"spec"`
}

// checkEveryAuthoredObjectHasAnIcon walks every rendered document, and for
// each of the eleven authored kinds, fails on a missing icon, a reference
// that is not `aops:<name>`, an `aops:` name outside the closed set, a chart
// object sitting on its KIND DEFAULT, or two chart objects sharing one icon
// (design D-8, superseded 2026-12: every chart-rendered object gets its own
// identity — the kind default is the fallback for a USER-created object with
// no icon, never for anything the chart itself renders, and it is a failure
// for two shipped objects to share a name either).
func checkEveryAuthoredObjectHasAnIcon(t *testing.T, rendered string) {
	t.Helper()
	seen := 0
	byIcon := map[string]string{}
	for _, doc := range splitDocs(rendered) {
		var parsed iconObjectDoc
		if err := yaml.Unmarshal([]byte(doc), &parsed); err != nil {
			continue
		}
		if !iconAuthoredKinds[parsed.Kind] {
			continue
		}
		seen++
		icon := parsed.Spec.Icon
		who := parsed.Kind + "/" + parsed.Metadata.Name
		name, ok := strings.CutPrefix(icon, "aops:")
		switch {
		case icon == "":
			t.Errorf("%s renders no spec.icon:\n%s", who, doc)
			continue
		case !ok:
			t.Errorf("%s declares %q, not an aops: reference:\n%s", who, icon, doc)
			continue
		case !iconBuiltinNames[name]:
			t.Errorf("%s declares aops:%s, outside the built-in set:\n%s", who, name, doc)
			continue
		case iconKindDefaultNames[name]:
			t.Errorf("%s sits on its kind default aops:%s — a chart-rendered object must declare its own icon", who, name)
			continue
		}
		if other, dup := byIcon[icon]; dup {
			t.Errorf("%s and %s both declare %s — every chart-rendered object needs its own icon", who, other, icon)
			continue
		}
		byIcon[icon] = who
	}
	if seen == 0 {
		t.Fatal("no authored-kind object rendered at all — the fixture is wrong, not the chart")
	}
}

// TestEveryAuthoredObjectDeclaresAnIcon renders every bundle on, in both
// wiring modes, and verifies every authored-kind object the chart ships
// declares an icon from the built-in set (entity-icons D-8). Every chart
// object was given one in section 7 — this is the test that keeps it true.
func TestEveryAuthoredObjectDeclaresAnIcon(t *testing.T) {
	everyBundleArgs := []string{
		"--set", "reaper.enabled=true",
		"--set", "kubernetes.enabled=true",
		"--set", "kubernetes.wiringEnabled=true",
		"--set", "kubernetes.pipelines.observe.enabled=true",
		"--set", "kubernetes.pipelines.admin.enabled=true",
		// allowMutations=true is what renders the k8s-admin toolset — the
		// old fixture left it off and never saw the kubernetes bundle's own
		// admin-route objects (entity-icons D-8, #596 review).
		"--set", "kubernetes.allowMutations=true",
		"--set", "global.demo.wiringShowcase=true",
		"--set", "prometheus.enabled=true",
		"--set", "prometheus.wiringEnabled=true",
		// mcp.enabled=false by default — off meant the fixture never saw
		// prometheus-api/prometheus-observability either.
		"--set", "prometheus.mcp.enabled=true",
		"--set", "prometheus.mcp.url=http://prometheus.example.org",
		"--set", "prometheus.alertmanager.defaultSource.enabled=true",
		"--set", "home-assistant.enabled=true",
		"--set", "home-assistant.wiringEnabled=true",
		"--set", "home-assistant.mcp.enabled=true",
		"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
		"--set", "home-assistant.homeAssistant.credentials.controlToken=CTOK",
		"--set", "home-assistant.homeAssistant.credentials.operatorToken=OTOK",
		// adminMcp.enabled=false by default — off meant the fixture never
		// saw ha-admin-api/ha-admin (the admin MCPConfig and toolset).
		"--set", "home-assistant.adminMcp.enabled=true",
		"--set", "home-assistant.adminMcp.url=http://ha-mcp.example.org",
		"--set", "pulse.enabled=true",
		"--set", "pulse.wiringEnabled=true",
		"--set", "pulse.mcp.url=https://pulse.example.org",
		"--set", "pulse.mcp.observer.credentials.token=OBSTOK",
		"--set", "pulse.mcp.operator.credentials.token=OPTOK",
		"--set", "pulse.signal.defaultSource.enabled=true",
		"--set", "pulse.signal.defaultSource.baseUrl=https://pulse.example.org",
		"--set", "telegram.enabled=true",
		"--set", "telegram.surface.enabled=true",
		"--set", "telegram.surface.chatId=-100",
		"--set", "telegram.surface.credentials.botToken=x",
	}
	t.Run("pipelines", func(t *testing.T) {
		out := helmTemplate(t, append([]string{"--set", "global.agentops.wiringMode=pipelines"}, everyBundleArgs...)...)
		checkEveryAuthoredObjectHasAnIcon(t, out)
	})
	t.Run("coordinator", func(t *testing.T) {
		out := helmTemplate(t, append([]string{"--set", "global.agentops.wiringMode=coordinator"}, everyBundleArgs...)...)
		checkEveryAuthoredObjectHasAnIcon(t, out)
	})
}

// TestAnEmptyIconOverrideStillRendersTheKindDefault pins the gap section 7
// closed: the pre-existing Pipeline `{{- with .icon }}` pattern used to omit
// the field entirely on an explicit empty override, unlike every other
// object's `| default` pattern. An explicit empty string must still render
// the kind's own default, never nothing.
func TestAnEmptyIconOverrideStillRendersTheKindDefault(t *testing.T) {
	out := helmTemplate(t, "--set", "pipelines[0].name=extra-pipe", "--set", "pipelines[0].profile=anything", "--set", "pipelines[0].icon=")
	doc := findDocByKindAndName(t, out, "Pipeline", "extra-pipe")
	if !strings.Contains(doc, `icon: "aops:pipeline"`) {
		t.Errorf("an empty override must still render the kind default:\n%s", doc)
	}
}

// TestAClearedIconOnAChartShippedObjectRendersItsOwnDefaultNeverTheKindDefault
// pins the #596 review finding closed: a chart TEMPLATE's own internal
// `| default "aops:<kind-default>"` fallback — the safety net for a
// genuinely user-created object's cleared override — must never be the one a
// SHIPPED object's sibling routes fall back to, or clearing one (or both)
// collapses them onto one shared icon. Each bundle route below has its own
// D-8 name; this clears BOTH siblings of a chart-rendered pair at once and
// checks each still renders its own, distinct, non-kind-default icon.
func TestAClearedIconOnAChartShippedObjectRendersItsOwnDefaultNeverTheKindDefault(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		args      []string
		kind      string
		wantIcons map[string]string // object name -> expected icon
	}{
		{
			name: "kubernetes pipelines, both routes cleared",
			mode: "pipelines",
			args: []string{
				"--set", "kubernetes.enabled=true", "--set", "kubernetes.wiringEnabled=true",
				"--set", "kubernetes.allowMutations=true",
				"--set", "kubernetes.pipelines.observe.enabled=true", "--set", "kubernetes.pipelines.admin.enabled=true",
				"--set", "kubernetes.pipelines.observe.icon=", "--set", "kubernetes.pipelines.admin.icon=",
			},
			kind: "Pipeline",
			wantIcons: map[string]string{
				"k8s-observe": "aops:k8s-observe",
				"k8s-operate": "aops:k8s-operate",
			},
		},
		{
			name: "kubernetes capabilities (coordinator mode), both routes cleared",
			mode: "coordinator",
			args: []string{
				"--set", "kubernetes.enabled=true", "--set", "kubernetes.wiringEnabled=true",
				"--set", "kubernetes.allowMutations=true",
				"--set", "kubernetes.pipelines.observe.enabled=true", "--set", "kubernetes.pipelines.admin.enabled=true",
				"--set", "kubernetes.pipelines.observe.icon=", "--set", "kubernetes.pipelines.admin.icon=",
			},
			kind: "AgentCapability",
			wantIcons: map[string]string{
				"k8s-observe": "aops:k8s-observe",
				"k8s-operate": "aops:k8s-operate",
			},
		},
		{
			name: "pulse pipelines, both routes cleared",
			mode: "pipelines",
			args: []string{
				"--set", "pulse.enabled=true", "--set", "pulse.wiringEnabled=true",
				"--set", "pulse.pipelines.observer.icon=", "--set", "pulse.pipelines.operator.icon=",
			},
			kind: "Pipeline",
			wantIcons: map[string]string{
				"pulse-observer": "aops:pulse-observer-capability",
				"pulse-operator": "aops:pulse-operator-capability",
			},
		},
		{
			name: "pulse capabilities (coordinator mode), both routes cleared",
			mode: "coordinator",
			args: []string{
				"--set", "pulse.enabled=true", "--set", "pulse.wiringEnabled=true",
				"--set", "pulse.pipelines.observer.icon=", "--set", "pulse.pipelines.operator.icon=",
			},
			kind: "AgentCapability",
			wantIcons: map[string]string{
				"pulse-observer": "aops:pulse-observer-capability",
				"pulse-operator": "aops:pulse-operator-capability",
			},
		},
		{
			name: "home-assistant pipelines, both routes cleared",
			mode: "pipelines",
			args: []string{
				"--set", "home-assistant.enabled=true", "--set", "home-assistant.wiringEnabled=true",
				"--set", "home-assistant.homeAssistant.endpoint=https://ha.example.org",
				"--set", "home-assistant.homeAssistant.credentials.controlToken=CTOK",
				"--set", "home-assistant.homeAssistant.credentials.operatorToken=OTOK",
				"--set", "home-assistant.pipelines.control.icon=", "--set", "home-assistant.pipelines.ops.icon=",
			},
			kind: "Pipeline",
			wantIcons: map[string]string{
				"ha-control": "aops:ha-control",
				"ha-ops":     "aops:ha-ops",
			},
		},
		{
			name: "claude runtime, icon cleared",
			mode: "pipelines",
			args: []string{
				"--set", "claude.enabled=true", "--set", "claude.image=test:latest",
				"--set", "claude.icon=",
			},
			kind: "AgentRuntime",
			wantIcons: map[string]string{
				"claude": "aops:claude-runtime",
			},
		},
		{
			name: "pi runtime, icon cleared",
			mode: "pipelines",
			args: []string{
				"--set", "pi.enabled=true", "--set", "pi.image=test:latest",
				"--set", "pi.provider=anthropic", "--set", "pi.model=test",
				"--set", "pi.icon=",
			},
			kind: "AgentRuntime",
			wantIcons: map[string]string{
				"pi": "aops:pi-runtime",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--set", "global.agentops.wiringMode=" + tc.mode}, tc.args...)
			out := helmTemplate(t, args...)
			seenIcons := map[string]bool{}
			for name, want := range tc.wantIcons {
				doc := findDocByKindAndName(t, out, tc.kind, name)
				if !strings.Contains(doc, fmt.Sprintf("icon: %q", want)) {
					t.Errorf("%s/%s: want icon %q, got:\n%s", tc.kind, name, want, doc)
				}
				if seenIcons[want] {
					t.Errorf("icon %q reused across sibling routes — clearing both collapsed them onto one icon", want)
				}
				seenIcons[want] = true
				if iconKindDefaultNames[strings.TrimPrefix(want, "aops:")] {
					t.Errorf("%s/%s: %q is a KIND DEFAULT, not this object's own shipped identity", tc.kind, name, want)
				}
			}
		})
	}
}
