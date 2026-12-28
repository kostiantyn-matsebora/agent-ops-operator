package domain

// Names a channel adapter's workload and Service can take.
const (
	// AdapterWorkloadPrefix prefixes the workload and Service of an adopter's
	// channel adapter: agentops-adapter-<name>.
	AdapterWorkloadPrefix = "agentops-adapter-"
	// ConsoleBackendWorkload names the console backend's workload and Service,
	// symmetric with the console frontend's agentops-console-frontend.
	ConsoleBackendWorkload = "agentops-console-backend"
	// ProductComponentLabel is the label the chart stamps on an object that is
	// the product's own component rather than an adopter's.
	ProductComponentLabel = "app.kubernetes.io/name"
	// ConsoleComponent is ProductComponentLabel's value on the console's
	// ChannelAdapter.
	ConsoleComponent = "agentops-console"
)

// AdapterWorkloadName names the workload and Service of one ChannelAdapter.
//
// The console is the product's own multi-role component (a channel adapter, a
// signal adapter and the browser-facing backend), so it carries a fixed name
// its frontend can proxy to whatever the CR is called. It is recognised by the
// chart's component label, never by the CR's name, which is configurable.
// Every other adapter is agentops-adapter-<name>. The adapter contract is the
// same for both: only the name differs.
func AdapterWorkloadName(adapterName string, labels map[string]string) string {
	if labels[ProductComponentLabel] == ConsoleComponent {
		return ConsoleBackendWorkload
	}
	return AdapterWorkloadPrefix + adapterName
}
