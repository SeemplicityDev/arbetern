# Containers

Code sessions can run containers: `docker` and `docker compose` work in the session's shell, for the services a repository's tests or app need, such as a database, a cache or a queue. The engine runs beside the session, in the same pod, and pulls its images through the session's [downloads](DOWNLOADS.md). Nothing has to be installed or listed per image.

It is off by default, and the chart turns it on only for pods that have a kernel of their own. Read [What it takes](#what-it-takes) first.

## How it works

- With `containers.enabled`, the Job of a code session has two containers from the one session image. The session's own container is what it always was: uid 10001, no capabilities, a read-only root filesystem. Beside it runs the **engine container**: Docker's daemon as root and privileged, started before the session and stopped when the session exits, so it never holds the Job open.
- The two share the pod's network, the workspace, the home directory, `/tmp` and `/run`, where the engine's socket is. In the session, `docker` talks to that socket (`DOCKER_HOST`, and the usual `/var/run/docker.sock`); the socket belongs to the session's group.
- The engine container is `arbetern-session containers`, the session image's own command. It removes what an engine that ran before it left behind, lets the engine give each container resource limits of its own, waits until the session has said how downloads reach the gateway, and then becomes the Docker daemon.
- The session's supervisor waits up to 45 seconds for the engine to answer. If it does not, the session starts without it and its transcript has a note with the reason.
- The engine's bridge networks come from `containers.addressPool`, `198.18.0.0/15` by default, a /24 each. That range is set aside for benchmarks and no cluster or cloud network routes it, so a network the engine creates never shadows the cluster's DNS or the gateway.

What a session can do with it:

- Pull any image from a registry among the [download hosts](DOWNLOADS.md#hosts), Docker Hub by default.
- Run containers and `docker compose` projects. A published port is at `127.0.0.1` for the session's commands, and containers find each other by name on a network of their own.
- Mount paths of the workspace, the home directory and `/tmp` into a container: they are at the same paths for the engine.
- Build images with `docker build` and `docker buildx`, from what is in the workspace.

What it cannot do:

- **Reach outside from inside a container.** Containers share the pod's network policy and hold no session token, so they reach each other and the ports they publish, and nothing else. A build step or an entrypoint that downloads fails; the session downloads what is needed in the workspace first and mounts or copies it in.
- **Push.** Downloads carry `GET` and `HEAD` only, so no image leaves the session.
- **Outlive the session.** Images, containers, volumes and the build cache live in the pod's `containers.dataSize` and are gone with it. Within a session they stay, so a second `docker run` of the same image starts at once.
- **Use more than its share.** All containers of a session run inside the engine container's limits (`containers.resources`), apart from the session's own, so a container that runs out of memory cannot take the session down with it.

## What it takes

**A sandbox runtime.** The engine needs root and every capability, and on a cluster's default runtime a privileged container is root on the node. `containers.enabled` therefore requires `sizes.code.runtimeClassName`: a RuntimeClass that gives each pod a kernel of its own, such as a microVM runtime. The engine's privileges then end at that pod's own kernel, and the node and the other pods are out of its reach. The chart refuses to render without it, and admission accepts the engine container only in pods of that RuntimeClass.

On Amazon EKS Auto Mode that is `isolated-sandbox` ([AWS: Sandboxing on Amazon EKS](https://docs.aws.amazon.com/eks/latest/userguide/sandboxing.html)), which runs each pod in a Nitro Sandbox and needs Kubernetes 1.36 or later. There:

- A sandbox is sized from the pod's requests and cannot use more than it requests, whatever its limits say. Request what the session and its containers need (`sizes.code.resources`, `containers.resources`).
- Each sandbox has its own network and disk throttles, 100 Mbit/s and 50 MB/s by default, which annotations on the pod raise (`podAnnotations`).
- The nodes session pods land on must be of an instance type that supports sandboxes; with a `nodeSelector` of your own, check its pool against that list.

**The image.** The `docker` tool in [runner/tools.yaml](../runner/tools.yaml) puts the engine, the command line and the compose and buildx plugins in the session image, and `iptables` and `nftables` come with them. An image without the tool still runs sessions: the engine container fails, and each code session notes that the engine was left out.

**Downloads.** Without [downloads](DOWNLOADS.md) the engine works but can pull nothing.

**Room in the quota.** A code session pod requests the code size plus `containers.resources`, 3 CPU and 8Gi of memory with the defaults. Raise `quota`, or lower `sessions.maxOpen`, to match.

## Settings

In `helm-sessions`:

```yaml
sizes:
  code:
    runtimeClassName: isolated-sandbox   # the cluster's sandbox RuntimeClass
containers:
  enabled: true
  dataSize: 20Gi                 # images, containers and volumes
  addressPool: 198.18.0.0/15     # the engine's networks, a /24 each
  resources:
    requests:
      cpu: "1"
      memory: 4Gi
      ephemeral-storage: 1Gi
    limits:
      memory: 4Gi
      ephemeral-storage: 22Gi
```

`sizes.light.runtimeClassName` puts light sessions under a RuntimeClass too; it is independent of the engine, which only code sessions get.

The server needs no setting for the engine. Whether a pod has one is the pod's own word at check-in, and the session is then told how to use it.

## What the model sees

- A Containers section in its instructions, when the engine answered: `docker` and `docker compose`, published ports at `127.0.0.1`, which paths can be mounted, and that containers have no way out.
- `DOCKER_HOST` in its shell.

## Troubleshooting

| What you see | Where to look |
|---|---|
| The chart fails with "containers.enabled needs sizes.code.runtimeClassName" | Name the cluster's sandbox RuntimeClass. Without one the engine would be root on the node. |
| A session's detail says "session pods must have no ephemeral containers, and no init container but the container engine …" | The Job template and the admission rules disagree: they come from different releases of `helm-sessions`, or the server still mounts an older Job-templates ConfigMap. |
| Session note "the container engine was left out: it did not answer within 45s" | `kubectl logs job/arbetern-session-<id> -c containers`. "this image has no dockerd" means the image was built without the `docker` tool. |
| The `containers` container logs "this session has no downloads, so images cannot be pulled" | The session has no downloads: the policy does not give `downloads` to the person, or no host is listed. |
| A pull fails with `403` | The registry, or the host it redirected to, is not a download host. See [DOWNLOADS.md](DOWNLOADS.md#troubleshooting). |
| A service is not at `localhost` | Use `127.0.0.1`. Some sandbox runtimes write the pod's `/etc/hosts` themselves. |
| A container is killed for memory | All containers share `containers.resources.limits.memory`. Raise it, with the request. |
| The pod stays `Pending` | No node offers the RuntimeClass, or the quota has no room for the larger pod. `kubectl describe pod` says which. |

## Security

- The boundary is the pod's own kernel. Inside it the engine container has every privilege, and a session with a shell can reach the engine's socket, so treat the whole pod as one trust zone: whatever runs in a container can do what the session's shell can do, and no more.
- The session's own container keeps its restrictions. Admission holds every other container of a session pod to them, and accepts as the engine only a container named `containers` that runs the pinned session image with its one command, restarts with the pod, mounts no Secret, and sits in a pod of the code size's RuntimeClass.
- The engine container gets no session token: the token's Secret is mounted in the session's container only. A container reaches the gateway's address but has nothing to present there.
- The pod's NetworkPolicy applies to everything in it, containers included, and is enforced outside the pod.
- The engine has no route to a registry of its own. What it pulls, it pulls through the gateway's rules for the session: listed hosts, while a request runs, in the audit log.
