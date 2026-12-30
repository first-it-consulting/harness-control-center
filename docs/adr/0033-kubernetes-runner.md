# ADR-0033: A runner can run its agents as pods in a Kubernetes cluster

- Status: proposed
- Date: 2026-12-22

## Context

Today a runner is one machine: a Linux host with KVM (Firecracker,
ADR-0001) or a Mac (vz, ADR-0016). Many people who run a homelab or a small
company already have a Kubernetes cluster, and that is where they want
their agents: on the nodes they already run, scheduled and limited like
everything else, without a separate KVM host.

A plain pod is not a sandbox in our sense. Containers share the node's
kernel, and one kernel bug is a full escape (ADR-0001). We assume agents
can be hostile, so a Kubernetes runner is only acceptable if each agent
pod gets its own isolation boundary and keeps every other control we have:
egress only through the per-job proxy, credentials never in the sandbox,
the Control Center only ever initiating, budget and timeouts enforced.

Two runtimes give a pod more than a shared kernel, both through a
RuntimeClass:

- **Kata Containers**: each pod is a lightweight VM (QEMU, Cloud
  Hypervisor or Firecracker under the hood). A hardware VM boundary, the
  same class of isolation as our Firecracker and vz providers. It needs
  virtualization on the nodes. Nested virtualization on Proxmox nodes
  works, so Kata is possible on VM-based clusters too.
- **gVisor** (`runsc`): a kernel written in Go that runs in user space and
  answers the pod's system calls itself, so the pod never talks to the
  node's kernel directly. It needs no virtualization and installs easily.
  But it is **not a hardware VM boundary**: a bug in gVisor, or in the
  narrow set of host system calls it still makes, can reach the node. It
  is much stronger than a plain container and weaker than a VM.

Some clusters (the first one this ADR is written for, among them) have no
Kata today but can run gVisor. ADR-0001 already names gVisor as the
fallback where nested virtualization is missing; this ADR applies the same
ranking to Kubernetes.

## Decision

- **A third sandbox provider, `kubernetes`.** It implements
  `sandbox.Provider` like `firecracker` and `vz`: one pod per job, started
  and removed by the runner. The runner, the job state machine, the queue,
  schedules, the contact lease, the policy engine and the egress proxy stay
  the same code. The runner daemon (`hcc runner`) itself runs in the
  cluster as a single-replica Deployment in its own namespace, with its
  state on a PersistentVolumeClaim.
- **Isolation is required, never assumed.** The runner's config names a
  RuntimeClass, and the runner refuses to start a job without one. It does
  not trust the class's name: it reads the RuntimeClass object and checks
  its `handler` against a fixed list (`kata`, `kata-*` → VM boundary;
  `runsc`, `gvisor` → user-space kernel). Any other handler, including
  `runc` or an empty one, is refused with a plain sentence. It checks at
  start-up and again before every job, so a class edited after start-up is
  caught.
- **gVisor is allowed, but rated and said honestly.** A user-space-kernel
  runtime needs an explicit runner setting,
  `sandbox.allowUserSpaceKernel: true`, off by default, set on the runner
  page with the sentence: "gVisor is not a virtual machine. It is much
  safer than a plain container, but a bug in it can reach the node. Prefer
  Kata where your nodes allow virtualization." A job on such a runner adds
  a risk reason, "runs under gVisor, a user-space kernel, not a virtual
  machine", which rates **at least medium** under ADR-0028. The reason
  shows in `hcc explain`, the run confirmation, the runner page and the
  run page. A Kata runner adds no risk; it is said ("runs in a Kata VM on
  Kubernetes"), like the other providers.
- **Egress only through the runner's proxy, never a sidecar.** A proxy
  sidecar would share the agent's network namespace, so the agent could
  reach whatever the sidecar can. The per-job proxy therefore runs in the
  runner pod, on a port of its own per job, and the agent pod has:
  - a default-deny egress NetworkPolicy that allows exactly one
    destination: the runner pod on that job's port;
  - an ingress NetworkPolicy on the runner pod that lets only the pod
    labelled with that job's id reach that port, so one agent cannot use
    another job's proxy, its allowlist or its credentials;
  - a per-job token the proxy checks on every CONNECT, as a second lock in
    case a policy is missing;
  - `dnsPolicy: None` with no nameserver: the proxy resolves names
    (CONNECT by name), exactly as in the other providers, and rules accept
    host names only.
  NetworkPolicy is only real when the cluster's network plugin enforces
  it (Cilium and Calico do, flannel alone does not). The runner proves it
  at start-up and on every settings change by starting a probe pod under
  the same policies that tries to reach an outside address and the
  Kubernetes API; if either answers, the runner refuses to run jobs and
  says why.
- **Nothing secret lands in the cluster's store.** Credentials stay in the
  runner pod, from a Kubernetes Secret mounted only there; the broker adds
  them on the way out, as today. Agent pods get
  `automountServiceAccountToken: false`, no Secrets, no ConfigMaps and no
  host paths. The task (which may carry ADR-0020 secrets) is not put in a
  ConfigMap: the agent pod's init fetches it once from the runner over its
  allowed connection, with the job token, and the runner refuses a second
  fetch. Results go back the same way, size-limited, and are re-packed by
  `internal/results`. The console is the pod's log, read by the runner;
  the result markers stay the same.
- **The pod is locked down beyond the runtime.** No privileged mode, no
  host network, PID or IPC, all capabilities dropped, seccomp
  `RuntimeDefault`, a read-only root filesystem, the workspace and the
  results on size-limited `emptyDir` volumes. CPUs and memory become equal
  requests and limits, the disk an `ephemeral-storage` limit, the timeout
  `activeDeadlineSeconds`; the kill switch deletes the pod with a zero
  grace period.
- **The runner has the least rights that work.** Its ServiceAccount has a
  Role in its own namespace only: create, read, delete pods and
  NetworkPolicies, read pod logs, read RuntimeClasses (a ClusterRole with
  only `get` on RuntimeClasses). No cluster-admin, no access to other
  namespaces, no Secrets beyond its own.
- **The Control Center still only initiates.** It reaches the runner with
  the person's own kubeconfig context, through the Kubernetes API, by
  running `hcc runner stdio` in the runner pod (the same exec path as
  `kubectl exec`). The runner opens no Service, no Ingress and no network
  port. A runner's target is written `kubernetes:<context>/<namespace>`.
- **Images are OCI images pinned by digest.** The same rootfs that the
  other providers boot is packaged as an OCI image and pushed to a
  registry the person names. The runner refuses an image given by tag
  without a digest. A harness update (ADR-0032) builds and pushes a new
  image and swaps the digest after the running jobs end; "roll back"
  restores the previous digest. The guest's init learns to run without
  root, because the pod runs as a non-root user.
- **Set-up is one command, shown in the UI.** `hcc runner install
  kubernetes --context <ctx> --namespace <ns> --runtime-class <name>`
  checks the cluster first (RuntimeClass handler, a NetworkPolicy-enforcing
  plugin, a registry it can push to), then prints the manifests it would
  apply and applies them only after confirmation. The Runners page has an
  "Add a Kubernetes runner" form that shows the same checks and the
  command.
- **GitOps clusters are never changed behind their back.** Many clusters
  are run by Flux or Argo CD, where Git is the only source of truth and a
  manual `kubectl apply` is either reverted or drifts silently. The install
  command detects Flux (`kustomizations.kustomize.toolkit.fluxcd.io`) and
  Argo CD (`applications.argoproj.io`) and then applies nothing: it writes
  the manifests to a directory (`--out <dir>`) for the person to commit to
  their repository, and checks the result once their tool has rolled it
  out. The runner itself only creates and deletes its own short-lived job
  pods and NetworkPolicies in its namespace, which the person's GitOps
  tool must be told to ignore (a label selector the command prints).

## Alternatives considered

- **Plain pods (runc).** Refused: a shared kernel is exactly what ADR-0001
  rules out.
- **A proxy sidecar per agent pod.** Refused: it shares the agent's
  network namespace, see above.
- **Firecracker inside a privileged runner pod** on nodes with `/dev/kvm`.
  Strong isolation for the agents, but a privileged runner pod is root on
  the node if the runner is ever compromised, and it bypasses the
  cluster's own scheduling and limits. Kept as a possible later option,
  not the default.
- **One runner per node as a DaemonSet.** More moving parts and no gain
  for a single-namespace runner; the scheduler already spreads the pods.

## Consequences

- People with a Kubernetes cluster can run agents without a separate KVM
  host. With Kata they get the same isolation class as Firecracker; with
  gVisor they get less, and every place that shows a risk says so.
- A new trust boundary: the cluster's network plugin. The start-up probe
  makes a missing NetworkPolicy enforcement visible instead of silent.
  `docs/threat-model.md` gains the Kubernetes runner (adversary: a hostile
  agent pod reaching the node, another pod or the API server) when the
  provider is implemented.
- The guest init must run as non-root and fetch its task over the network
  instead of reading a drive; the image build gains an OCI output and a
  push step.
- e2e tests need a cluster: a kind cluster with gVisor in CI, and a real
  run on a Kata cluster before a release that changes the provider.
- The first target cluster is k3s (amd64) with Cilium as its network
  plugin, which enforces NetworkPolicy, and an in-cluster registry; it has
  no gVisor or Kata yet, and everything on it is installed through Flux.
  gVisor on k3s means `runsc` and its containerd shim on each node, a
  `runsc` runtime in k3s's containerd config template, and a RuntimeClass
  with handler `runsc`. On a Flux cluster that arrives as manifests in the
  person's repository (a node-installer DaemonSet that places the binaries
  and the config, plus the RuntimeClass), reviewed and rolled out by Flux
  like any other change. `hcc runner install kubernetes` only checks for
  the runtime and can write those manifests with `--out`; it never
  installs a runtime on a node itself.
- Phases, gVisor first because it needs no virtualization on the nodes:
  (1) the provider with gVisor, the handler check, the policies, the probe
  and the risk reason; (2) the install command and the Runners form;
  (3) harness updates by digest; (4) Kata, which only adds its handlers to
  the allowed list and drops the risk reason.
