package integration

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/wiring/domain/configschema"
)

// console-modular-architecture, chart section: the console is TWO workloads —
// the backend (the ChannelAdapter's, reconciler-owned) and the frontend (the
// chart's own). These tests pin the properties a template edit breaks quietly:
// what each workload holds, what each policy selects, and what the values do.

// consoleObj is the part of a rendered object these tests read.
// consoleProbe is the part of a kubelet probe the frontend tests pin.
type consoleProbe struct {
	HTTPGet *struct {
		Path string `json:"path"`
		Port string `json:"port"`
	} `json:"httpGet"`
	TCPSocket any `json:"tcpSocket"`
}

type consoleObj struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int            `json:"replicas"`
		Selector json.RawMessage `json:"selector"`
		Template struct {
			Metadata struct {
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				ServiceAccountName           string `json:"serviceAccountName"`
				AutomountServiceAccountToken *bool  `json:"automountServiceAccountToken"`
				Volumes                      []any  `json:"volumes"`
				Containers                   []struct {
					Image        string                             `json:"image"`
					Env          []struct{ Name, Value string }     `json:"env"`
					EnvFrom      []any                              `json:"envFrom"`
					VolumeMounts []struct{ Name, MountPath string } `json:"volumeMounts"`
					Ports        []struct {
						Name          string `json:"name"`
						ContainerPort int    `json:"containerPort"`
					} `json:"ports"`
					ReadinessProbe *consoleProbe `json:"readinessProbe"`
					LivenessProbe  *consoleProbe `json:"livenessProbe"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
		Strategy struct {
			Type string `json:"type"`
		} `json:"strategy"`
		PodSelector struct {
			MatchLabels map[string]string `json:"matchLabels"`
		} `json:"podSelector"`
		PolicyTypes []string `json:"policyTypes"`
		Ingress     []struct {
			From []struct {
				PodSelector *struct {
					MatchLabels map[string]string `json:"matchLabels"`
				} `json:"podSelector"`
				NamespaceSelector any `json:"namespaceSelector"`
			} `json:"from"`
			Ports []struct {
				Port int `json:"port"`
			} `json:"ports"`
		} `json:"ingress"`
		Ports []struct {
			Port int `json:"port"`
		} `json:"ports"`
		Port  int    `json:"port"`
		Image string `json:"image"`
	} `json:"spec"`
}

func consoleDoc(t *testing.T, out, kind, name string) consoleObj {
	t.Helper()
	doc := findDocByKindAndName(t, out, kind, name)
	var o consoleObj
	if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
		t.Fatalf("parsing %s/%s: %v\n%s", kind, name, err, doc)
	}
	return o
}

// svcSelector reads a Service's flat selector; deploySelector a Deployment's
// matchLabels. Both live under the one `selector` key.
func (o consoleObj) svcSelector(t *testing.T) map[string]string {
	t.Helper()
	m := map[string]string{}
	if err := json.Unmarshal(o.Spec.Selector, &m); err != nil {
		t.Fatalf("service selector: %v", err)
	}
	return m
}

func (o consoleObj) deploySelector(t *testing.T) map[string]string {
	t.Helper()
	var sel struct {
		MatchLabels map[string]string `json:"matchLabels"`
	}
	if err := json.Unmarshal(o.Spec.Selector, &sel); err != nil {
		t.Fatalf("deployment selector: %v", err)
	}
	return sel.MatchLabels
}

// selects reports whether a pod carrying labels is selected by selector.
func selects(selector, labels map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// The two pods' label sets. The backend's are the ones the ChannelAdapter
// reconciler sets on its pod (internal/channels' channelAdapterLabelKey and the
// shared adapter kind label) — the contract every policy selecting it relies
// on, restated here because the pod itself is not in a render.
func consolePodLabels(t *testing.T, out, adapterName string) (frontend, backend map[string]string) {
	t.Helper()
	fe := consoleDoc(t, out, "Deployment", "agentops-console-frontend")
	return fe.Spec.Template.Metadata.Labels, map[string]string{
		"app.kubernetes.io/name": "agentops-adapter",
		"agentops.dev/adapter":   adapterName,
	}
}

// 11.1: exactly ONE console backend workload, and it is the ChannelAdapter's —
// the chart renders no Deployment or Service for it, and the adapter names the
// backend image and port.
func TestConsoleBackendIsTheChannelAdaptersWorkload(t *testing.T) {
	out := helmTemplate(t, "--set", "console.name=my-console", "--set", "console.backend.port=9100")
	ca := consoleDoc(t, out, "ChannelAdapter", "my-console")
	if !strings.Contains(ca.Spec.Image, "agentops-console-backend:") {
		t.Fatalf("the ChannelAdapter must run the console backend image, got %q", ca.Spec.Image)
	}
	if ca.Spec.Port != 9100 {
		t.Fatalf("spec.port must be console.backend.port, got %d", ca.Spec.Port)
	}
	deployments := 0
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Deployment\nmetadata:") && strings.Contains(doc, "agentops-console") {
			deployments++
		}
		if strings.Contains(doc, "kind: Service\nmetadata:") && strings.Contains(doc, "agentops-adapter-my-console") {
			t.Fatalf("the chart must not render the backend Service (the reconciler owns it):\n%s", doc)
		}
	}
	if deployments != 1 {
		t.Fatalf("the chart renders exactly the frontend Deployment among console workloads, got %d", deployments)
	}
	if strings.Contains(out, "agentops-adapter-my-console\n          image:") {
		t.Fatal("no console backend Deployment is chart-rendered")
	}
	// the SignalAdapter stays served by it
	if sa := findDocByKindAndName(t, out, "SignalAdapter", "my-console"); !strings.Contains(sa, "name: my-console") || strings.Contains(sa, "image:") {
		t.Fatalf("SignalAdapter must be servedBy the ChannelAdapter, with no image:\n%s", sa)
	}
}

// 11.2: the frontend is nginx and holds no credential, no mounted token and no
// env. It runs as the floor identity, and its one volume is the scratch /tmp
// nginx writes its pid file to.
func TestConsoleFrontendHoldsNothing(t *testing.T) {
	out := helmTemplate(t)
	fe := consoleDoc(t, out, "Deployment", "agentops-console-frontend")
	pod := fe.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Fatal("the frontend pod must not mount a ServiceAccount token")
	}
	if pod.ServiceAccountName != "agentops-runtime" {
		t.Fatalf("the frontend runs as the floor account, got %q", pod.ServiceAccountName)
	}
	if len(pod.Volumes) != 1 || len(pod.Containers) != 1 {
		t.Fatalf("the frontend is one container with one scratch volume:\n%+v", pod)
	}
	c := pod.Containers[0]
	if len(c.EnvFrom) != 0 || len(c.VolumeMounts) != 1 || c.VolumeMounts[0].MountPath != "/tmp" {
		t.Fatalf("the frontend takes no envFrom and mounts only /tmp: it holds no Secret: %+v", c)
	}
	if len(c.Env) != 0 {
		t.Fatalf("the frontend is nginx with its config in the image, so it takes no env, got %v", c.Env)
	}
	if !strings.Contains(c.Image, "agentops-console-frontend:") {
		t.Fatalf("frontend image: %q", c.Image)
	}
	if fe.Spec.Strategy.Type != "RollingUpdate" {
		t.Fatalf("the frontend rolls, got %q", fe.Spec.Strategy.Type)
	}
	if fe.Spec.Replicas == nil || *fe.Spec.Replicas != 1 {
		t.Fatalf("console.frontend.replicas defaults to 1")
	}
	// the floor is bound to nothing: no binding names it as a subject for the
	// frontend's own reach (the rbac tests own the floor; this pins the pod)
	scaled := consoleDoc(t, helmTemplate(t, "--set", "console.frontend.replicas=3"), "Deployment", "agentops-console-frontend")
	if *scaled.Spec.Replicas != 3 {
		t.Fatal("console.frontend.replicas must scale the frontend")
	}
	svc := consoleDoc(t, out, "Service", "agentops-console")
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
		t.Fatalf("Service agentops-console serves console.port: %+v", svc.Spec.Ports)
	}
}

// The frontend's probe is an httpGet on a port of its own, never a tcpSocket on
// the page port: the page port admits only the release namespace, and the
// kubelet's probe from the node was dropped there on Cilium.
func TestConsoleFrontendProbesTheHealthPort(t *testing.T) {
	fe := consoleDoc(t, helmTemplate(t), "Deployment", "agentops-console-frontend")
	c := fe.Spec.Template.Spec.Containers[0]
	ports := map[string]int{}
	for _, p := range c.Ports {
		ports[p.Name] = p.ContainerPort
	}
	if ports["http"] != 8080 || ports["health"] != 8081 {
		t.Fatalf("nginx listens on 8080 (page) and 8081 (health), got %v", ports)
	}
	for name, probe := range map[string]*consoleProbe{"readiness": c.ReadinessProbe, "liveness": c.LivenessProbe} {
		if probe == nil || probe.HTTPGet == nil || probe.TCPSocket != nil ||
			probe.HTTPGet.Path != "/healthz" || probe.HTTPGet.Port != "health" {
			t.Errorf("the %s probe must be httpGet /healthz on the health port: %+v", name, probe)
		}
	}
}

// The frontend is nginx with a fixed config: console.port moves the Service and
// nothing in the pod, and console.name never renames the backend, because the
// nginx config proxies to the fixed Service agentops-console-backend.
func TestConsoleFrontendFollowsConfiguredPortsAndProxiesTheFixedBackend(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.networkPolicy.enabled=true",
		"--set", "console.name=my-console", "--set", "console.port=9443", "--set", "console.backend.port=9100")
	fe := consoleDoc(t, out, "Deployment", "agentops-console-frontend")
	if c := fe.Spec.Template.Spec.Containers[0]; len(c.Env) != 0 || c.Ports[0].ContainerPort != 8080 {
		t.Fatalf("console.port must not move nginx's own listener or add env: %+v", c)
	}
	svc := consoleDoc(t, out, "Service", "agentops-console")
	if svc.Spec.Ports[0].Port != 9443 {
		t.Fatalf("Service port must be console.port: %+v", svc.Spec.Ports)
	}
	if be := consoleDoc(t, out, "NetworkPolicy", "agentops-console-backend"); be.Metadata.Name != "agentops-console-backend" {
		t.Fatalf("the backend policy keeps its fixed name: %+v", be.Metadata)
	}
	ca := consoleDoc(t, out, "ChannelAdapter", "my-console")
	if ca.Metadata.Labels["app.kubernetes.io/name"] != "agentops-console" {
		t.Fatalf("the ChannelAdapter's component label is how the manager names the backend workload: %v", ca.Metadata.Labels)
	}
	if !strings.Contains(findDocByKindAndName(t, out, "ChannelAdapter", "my-console"), "serviceAccountName: agentops-console-backend") {
		t.Fatal("the ChannelAdapter references the fixed backend account")
	}
}

// The live stream is SSE: ingress-nginx buffers a proxied response by default,
// which strands a viewer on a stale status while events pile up behind the
// proxy. The ingress turns buffering off and holds the stream open for an hour.
func TestConsoleIngressDisablesProxyBufferingForTheLiveStream(t *testing.T) {
	out := helmTemplate(t, "--set", "console.ingress.enabled=true",
		"--set", "console.ingress.host=aops.example.com")
	var ing struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal([]byte(findDocByKindAndName(t, out, "Ingress", "agentops-console")), &ing); err != nil {
		t.Fatalf("parsing ingress: %v", err)
	}
	a := ing.Metadata.Annotations
	if a["nginx.ingress.kubernetes.io/proxy-buffering"] != "off" ||
		a["nginx.ingress.kubernetes.io/proxy-read-timeout"] != "3600" ||
		a["nginx.ingress.kubernetes.io/proxy-send-timeout"] != "3600" {
		t.Fatalf("the ingress must let the SSE stream flow unbuffered and stay open: %v", a)
	}
}

// 11.3 + 11.4: every console policy and the Service select exactly the pods of
// the workload they name. Two layouts of names, so a label built from the wrong
// key (the Channel's name) is caught.
func TestConsolePoliciesSelectExactlyTheirOwnPods(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		cn   string
	}{
		{"defaults", nil, "console"},
		{"renamed", []string{"--set", "console.name=my-console", "--set", "console.channelName=my-channel"}, "my-console"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := helmTemplate(t, append([]string{"--set", "global.agentops.networkPolicy.enabled=true"}, tc.args...)...)
			fePods, bePods := consolePodLabels(t, out, tc.cn)

			frontendPol := consoleDoc(t, out, "NetworkPolicy", "agentops-console")
			backendPol := consoleDoc(t, out, "NetworkPolicy", "agentops-console-backend")
			svc := consoleDoc(t, out, "Service", "agentops-console")
			dep := consoleDoc(t, out, "Deployment", "agentops-console-frontend")

			must := func(who string, sel, own, other map[string]string) {
				t.Helper()
				if !selects(sel, own) {
					t.Errorf("%s selects %v, which its own pods (%v) do not carry", who, sel, own)
				}
				if selects(sel, other) {
					t.Errorf("%s selects %v, which the OTHER console workload's pods (%v) also carry", who, sel, other)
				}
			}
			must("the frontend policy", frontendPol.Spec.PodSelector.MatchLabels, fePods, bePods)
			must("the backend policy", backendPol.Spec.PodSelector.MatchLabels, bePods, fePods)
			must("the frontend Service", svc.svcSelector(t), fePods, bePods)
			must("the frontend Deployment selector", dep.deploySelector(t), fePods, bePods)

			// ingress only, on both
			for _, p := range []consoleObj{frontendPol, backendPol} {
				if len(p.Spec.PolicyTypes) != 1 || p.Spec.PolicyTypes[0] != "Ingress" {
					t.Errorf("%s must restrict ingress only, got %v", p.Metadata.Name, p.Spec.PolicyTypes)
				}
			}
			// the backend admits the FRONTEND ALONE: one source, the frontend's labels
			if len(backendPol.Spec.Ingress) != 1 || len(backendPol.Spec.Ingress[0].From) != 1 {
				t.Fatalf("the backend policy admits exactly one source: %+v", backendPol.Spec.Ingress)
			}
			from := backendPol.Spec.Ingress[0].From[0]
			if from.NamespaceSelector != nil || from.PodSelector == nil || !selects(from.PodSelector.MatchLabels, fePods) {
				t.Errorf("the backend must be admitted from the frontend pods only: %+v", from)
			}
			if selects(from.PodSelector.MatchLabels, map[string]string{"app.kubernetes.io/name": "agentops-adapter"}) {
				t.Error("the backend must not admit other adapters")
			}
		})
	}
}

// 11.4: the frontend keeps today's admission — its own namespace and the
// consoleFrom peers — and the manager's policy gains no frontend rule.
func TestConsoleFrontendAdmissionIsUnchangedAndManagerDoesNotAdmitIt(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.networkPolicy.enabled=true",
		"--set-json", `global.agentops.networkPolicy.consoleFrom=[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"ingress-ns"}}}]`)
	fe := consoleDoc(t, out, "NetworkPolicy", "agentops-console")
	// two rules: the page port from the namespace and consoleFrom, and the
	// kubelet's probe port from anywhere (a node is no pod)
	if len(fe.Spec.Ingress) != 2 || len(fe.Spec.Ingress[0].From) != 2 {
		t.Fatalf("the frontend admits its own namespace and the consoleFrom peer: %+v", fe.Spec.Ingress)
	}
	probe := fe.Spec.Ingress[1]
	if len(probe.From) != 0 || len(probe.Ports) != 1 || probe.Ports[0].Port != 8081 {
		t.Fatalf("the probe port is admitted with no source, like the manager's: %+v", probe)
	}
	if fe.Spec.Ingress[0].Ports[0].Port != 8080 {
		t.Fatalf("the page port is nginx's fixed 8080: %+v", fe.Spec.Ingress[0].Ports)
	}
	if fe.Spec.Ingress[0].From[0].PodSelector == nil || len(fe.Spec.Ingress[0].From[0].PodSelector.MatchLabels) != 0 {
		t.Error("the first source is the release namespace (an empty podSelector)")
	}
	manager := splitPolicies(out)["agentops-manager"]
	if strings.Contains(manager, "agentops-console-frontend") {
		t.Errorf("the manager must not admit the frontend:\n%s", manager)
	}
}

// 11.5: the backend's Role grants only get/list/watch and never secrets
// (TestConsoleRoleIsReadOnly asserts the full rule set); here the split release
// too, since its second Role is the other place a verb could appear.
func TestConsoleBackendRolesGrantNoWriteNorSecrets(t *testing.T) {
	out := helmTemplate(t, "--set", "global.agentops.conversationNamespace=convos")
	n := 0
	for _, doc := range splitDocs(out) {
		if strings.Contains(doc, "kind: Role\nmetadata:") && strings.Contains(doc, "name: agentops-console-backend\n") {
			n++
			rules := stripComments(doc)
			assertOnlyReadVerbs(t, rules, "console Role")
			assertRuleGrantsNone(t, rules, "console Role", "create", "update", "patch", "delete", "secrets", "*")
		}
	}
	if n != 2 {
		t.Fatalf("a split release renders the console's two Roles, got %d", n)
	}
}

// 11.7: values. Unknown module id and theme fail naming what is accepted;
// switches reach the backend's Channel config; the theme reaches it with a
// configSchema property.
func TestConsoleValuesModulesAndTheme(t *testing.T) {
	msg := helmTemplateErr(t, "--set", "console.modules.topolgy.enabled=false")
	for _, want := range []string{"topolgy", "config", "conversations", "overview", "queues", "topology"} {
		if !strings.Contains(msg, want) {
			t.Errorf("an unknown module id must name %q:\n%s", want, msg)
		}
	}
	msg = helmTemplateErr(t, "--set", "console.defaultTheme=neon")
	for _, want := range []string{"console.defaultTheme", "default", "neon"} {
		if !strings.Contains(msg, want) {
			t.Errorf("an unknown theme must name %q:\n%s", want, msg)
		}
	}

	out := helmTemplate(t, "--set", "console.modules.topology.enabled=false")
	var ch struct {
		Spec struct {
			Config struct {
				DefaultTheme string `json:"defaultTheme"`
				Modules      map[string]struct {
					Enabled bool `json:"enabled"`
				} `json:"modules"`
			} `json:"config"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal([]byte(consoleChannel(t, out)), &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Spec.Config.DefaultTheme != "default" {
		t.Errorf("defaultTheme must reach the Channel config, got %q", ch.Spec.Config.DefaultTheme)
	}
	for _, id := range []string{"config", "conversations", "overview", "queues", "topology"} {
		m, ok := ch.Spec.Config.Modules[id]
		if !ok || m.Enabled != (id != "topology") {
			t.Errorf("module %s: %+v (only topology is off)", id, m)
		}
	}
	// 11.10: the schema carries both, and the rendered config validates
	s := compiledAdapterSchema(t, out, "ChannelAdapter", "console")
	if vs := configschema.Validate(s, []byte(`{"defaultTheme":"neon"}`)); len(vs) == 0 {
		t.Error("an unknown defaultTheme must be a configSchema violation")
	}
	if vs := configschema.Validate(s, []byte(`{"defaultTheme":"default","modules":{"topology":{"enabled":false}}}`)); len(vs) != 0 {
		t.Errorf("a valid theme and module switch must validate: %v", vs)
	}
}

// 11.7.1: the retained keys still reach the backend, and a values file setting
// only retained keys renders what it rendered — the same Channel settings,
// the same names, the same Role.
func TestConsoleRetainedValuesStillReachTheBackend(t *testing.T) {
	out := helmTemplate(t,
		"--set", "console.name=con",
		"--set", "console.channelName=chan",
		"--set", "console.signalSourceName=src",
		"--set", "console.write.enabled=false",
		"--set", "console.metrics.url=http://metrics.example:8481",
		"--set", "console.displayName=Ops",
		"--set", "console.port=9443")
	ch := findDocByKindAndName(t, out, "Channel", "chan")
	for _, want := range []string{"adapter: con", `signalSource: "src"`, "writeEnabled: false", `metricsUrl: "http://metrics.example:8481"`, `displayName: "Ops"`, "authEnabled: true"} {
		if !strings.Contains(ch, want) {
			t.Errorf("the Channel config lost %q:\n%s", want, ch)
		}
	}
	if !strings.Contains(findDocByKindAndName(t, out, "SignalSource", "src"), "adapter: con") {
		t.Error("the SignalSource must keep naming the adapter")
	}
	if !strings.Contains(out, "name: agentops-console-backend\n") {
		t.Error("the backend's account and Role are named agentops-console-backend, not from console.name")
	}
	// the Secret's name and keys are unchanged by the split
	if secretDoc(out, "agentops-console-con") == "" {
		t.Error("the console Secret keeps its name")
	}
}

// 11.8: console.defaultLook: classic is tolerated (the notes warn), anything
// else unknown fails naming workspace; console.image is ignored and the notes
// name its replacements.
func TestConsoleRetiredValuesAreTolerated(t *testing.T) {
	out := helmTemplate(t, "--set", "console.defaultLook=classic")
	if ch := consoleChannel(t, out); !strings.Contains(ch, `defaultLook: "classic"`) {
		t.Errorf("classic must pass through unchanged:\n%s", ch)
	}
	if msg := helmTemplateErr(t, "--set", "console.defaultLook=sparkly"); !strings.Contains(msg, "workspace") {
		t.Errorf("an unknown look must name workspace:\n%s", msg)
	}

	// the retired image is never deployed
	retired := helmTemplate(t,
		"--set", "console.image.repository=ghcr.io/example/agentops-console",
		"--set", "console.image.tag=0.49.0")
	if strings.Contains(retired, "agentops-console:0.49.0") || strings.Contains(retired, "ghcr.io/example/agentops-console") {
		t.Error("console.image must not be deployed")
	}
	if !strings.Contains(retired, "agentops-console-backend:") || !strings.Contains(retired, "agentops-console-frontend:") {
		t.Error("the two new images are what is deployed")
	}

	notes := helmNotes(t, "--set", "pi.enabled=false", "--set", "console.defaultLook=classic",
		"--set", "console.image.repository=ghcr.io/example/agentops-console")
	for _, want := range []string{"console.backend.image", "console.frontend.image", "classic was removed", "workspace"} {
		if !strings.Contains(notes, want) {
			t.Errorf("the notes must carry %q", want)
		}
	}
	quiet := helmNotes(t, "--set", "pi.enabled=false")
	if strings.Contains(quiet, "classic was removed") || strings.Contains(quiet, "console.image is retired") {
		t.Error("the notes warn only when a retired value is set")
	}
}

// 11.9: the console's commandToken copy equals the manager's credential — on a
// fresh install that GENERATES it (the case an explicit value cannot show), on
// an upgrade with it pinned, and a cluster-less upgrade mints nothing at all.
func TestConsoleCommandTokenCopyIsTheManagersCredential(t *testing.T) {
	tokenOf := func(doc, key string) string {
		for _, l := range strings.Split(doc, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+": "); ok {
				return v
			}
		}
		return ""
	}

	// fresh install, nothing pinned: generated once, written twice
	out := helmTemplate(t)
	managerTok := tokenOf(secretDoc(out, "agentops-command-token"), "token")
	copyTok := tokenOf(secretDoc(out, "agentops-console-console"), "commandToken")
	if managerTok == "" || copyTok != managerTok {
		t.Fatalf("a generated credential must be the SAME value in both Secrets: manager %q, console copy %q", managerTok, copyTok)
	}
	if raw, err := base64.StdEncoding.DecodeString(managerTok); err != nil || len(raw) != 32 {
		t.Errorf("the generated credential is 32 characters: %v %q", err, raw)
	}

	// cluster-less upgrade, nothing pinned: no value is minted anywhere
	up := helmTemplate(t, "--is-upgrade")
	if secretDoc(up, "agentops-command-token") != "" {
		t.Error("a cluster-less upgrade must not mint the manager's credential")
	}
	if strings.Contains(secretDoc(up, "agentops-console-console"), "commandToken") {
		t.Error("a cluster-less upgrade must not mint the console's copy")
	}

	// pinned, both shapes of render: equal to the pinned value
	for _, extra := range [][]string{nil, {"--is-upgrade"}} {
		o := helmTemplate(t, append([]string{"--set", "commandAuth.token=pinned"}, extra...)...)
		want := base64.StdEncoding.EncodeToString([]byte("pinned"))
		if tokenOf(secretDoc(o, "agentops-command-token"), "token") != want || tokenOf(secretDoc(o, "agentops-console-console"), "commandToken") != want {
			t.Errorf("pinned credential must reach both Secrets (extra %v)", extra)
		}
	}
}
