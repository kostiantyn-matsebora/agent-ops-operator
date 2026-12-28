## MODIFIED Requirements

### Requirement: ChannelAdapter port yields a reconciler-owned Service
`ChannelAdapter.spec` SHALL support `port` with the same semantics as `SignalAdapter.spec.port`. When set, the reconciler owns a Deployment and a Service named after the adapter's workload — `agentops-adapter-<name>` — targeting the adapter pod on that port, and injects `LISTEN_ADDR` into the pod.

Charts ship no adapter connectivity. Clearing the field SHALL remove the Service.

The console is the one named exception. A `ChannelAdapter` carrying the label `app.kubernetes.io/name: agentops-console` is the product's own multi-role container, so its workload and Service are named `agentops-console-backend`, whatever the CR is called.

Everything else about the adapter contract is unchanged: the routes, the derived token, the CR name as routing key and the credential projection.

The pod keeps the generic adapter label `app.kubernetes.io/name: agentops-adapter`, so the manager's existing policy admits it. Only the CR carries `agentops-console` to select the fixed name.

#### Scenario: Port creates the Service
- **WHEN** a ChannelAdapter named `slack` sets `port: 8080`
- **THEN** Service `agentops-adapter-slack` exists targeting the pod's port 8080 and the pod runs with `LISTEN_ADDR` injected

#### Scenario: The console's adapter is named for the console backend
- **WHEN** a ChannelAdapter carrying the label `app.kubernetes.io/name: agentops-console` sets `port: 8080`, whatever its name
- **THEN** Deployment and Service `agentops-console-backend` exist, and `ADAPTER_NAME` and the derived token still follow the CR's name

#### Scenario: Removing the port removes the Service
- **WHEN** `port` is removed from the ChannelAdapter spec
- **THEN** the reconciler deletes the owned Service
