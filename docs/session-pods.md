# The sessions' Pods: volume, user, placement, owner

This page comes from section 4 of [install.md](install.md) ("A Dolt and a city").

This applies when sessions run as Pods (`sessions.provider: K8s`, or `Hybrid` with a `remoteMatch`). With `Hybrid`
and no `remoteMatch`, `gc` creates no Pod and the operator passes nothing of what follows.

- **The city's volume** (`GC_K8S_VOLUME_MOUNTS`). With `sessions.k8s.mountCityVolume: true` (the default) the
  operator tells `gc` to mount the city's own claim (`data-<city>-0`) in every session Pod, on `/workspace`, at the
  sub-directory of the city (`cities/<cityName>`). A volume mounted exactly on `/workspace` *holds the city* for
  `gc`: it copies nothing into the Pod, and what a session writes under `/workspace` is what the supervisor reads
  at `/gc/cities/<cityName>`. That is why it is the default: a session sees the city that the supervisor runs, and
  not a copy that drifts. `false` keeps the copy that `gc` makes into an `emptyDir` of each Pod. Further claims
  of your own go in `sessions.k8s.volumeMounts` (`claimName` of a claim that exists in the namespace, `mountPath`,
  `subPath`, `readOnly`: the names of a Kubernetes volume mount); `gc` refuses a read-only volume on `/workspace`,
  and so does the operator. `gc` also refuses a mount **below** `/workspace` when no volume holds the city there
  (`mountCityVolume: false`) and the image is not `prebaked`: it would copy the city over the mount. The operator
  refuses that too (`InvalidSpec`): mount the city volume, or set `sessions.k8s.prebaked`. `gc` checks the list again
  when its provider starts, and refuses what the operator did not see (a mount on `/city-stage`, or on the default
  Secret path `/tmp/claude-secret`): the cause is then in the supervisor's log, not in the status.
- **The user** (`GC_K8S_RUN_AS_USER`, `GC_K8S_RUN_AS_GROUP`, `GC_K8S_FS_GROUP`). When the operator mounts a volume
  in the sessions' Pods, they run as the user, group and `fsGroup` of the supervisor's Pod (from
  `supervisor.podSecurityContext`, or the default 10001, of which the fields that are set are passed). Without
  that, a volume that the two Pods share would not be writable on both sides. Do not set `LINUX_USERNAME` in
  `supervisor.env` with it: `gc` refuses it next to an explicit user. With an `fsGroup`, the operator also passes
  `GC_K8S_FS_GROUP_CHANGE_POLICY=OnRootMismatch` (the policy of the supervisor's Pod), for the reason given under
  "The city volume: access mode" in [install.md](install.md).
- **The placement** (`GC_K8S_NODE_SELECTOR`, `GC_K8S_TOLERATIONS`). `sessions.k8s.nodeSelector` and
  `sessions.k8s.tolerations`. Empty tolerations mean the supervisor's. An empty selector means the supervisor's
  **only when the sessions' Pods must share its node**: they mount the city volume and it is `ReadWriteOnce`. With a
  `ReadWriteMany` volume, or with `mountCityVolume: false`, an empty selector means none, and the sessions' Pods go
  where the scheduler and the cluster's own rules (an admission policy, for one) put them; set
  `sessions.k8s.nodeSelector` to pin them. Nothing is passed when nothing applies.
- **The owner** (`GC_K8S_OWNER_REFERENCE`). The operator passes the `City` as the owner of every session Pod (its
  `apiVersion`, `kind`, `name` and `uid`; the reference is not a controller and does not block deletion). The owner
  is the `City` and not the supervisor's Pod, which is replaced at every restart and whose sessions must outlive it.
  Consequence: **deleting the `City` removes its sessions' Pods**, by Kubernetes' garbage collector, which the
  operator does not help. A Pod that finishes (`Succeeded`, `Failed`) is not collected by this: its owner is alive,
  and clearing finished Pods is `gc`'s own cleanup. A session Pod made before the owner was passed keeps none.
