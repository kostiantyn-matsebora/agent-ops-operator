## [18.0.1] — 2026-10-25

### Fixed

- `adapterAuth`/`controlPlaneAuth`'s generated Secrets could only ever mint
  on a fresh `helm install`. An existing install adopting 18.0.0's new
  `controlPlaneAuth` token had no automatic path to it — the first upgrade
  that needed the Secret rendered nothing, leaving the manager pod stuck on
  `CreateContainerConfigError`. A render with real cluster access (a real
  `helm upgrade`, never `helm template`) now generates or adopts it on an
  upgrade too, via a new `agentops.clusterConnected` helper that probes
  `kube-system` rather than trusting `.Release.IsInstall` alone. A
  cluster-less renderer (`helm template`, CI, a GitOps repo-server) still
  renders neither Secret, unchanged.
