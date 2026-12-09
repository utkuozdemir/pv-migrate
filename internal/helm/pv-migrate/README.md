# pv-migrate

![Version: 0.0.0](https://img.shields.io/badge/Version-0.0.0-informational?style=flat-square) ![Type: application](https://img.shields.io/badge/Type-application-informational?style=flat-square) ![AppVersion: 0.0.0](https://img.shields.io/badge/AppVersion-0.0.0-informational?style=flat-square)

The helm chart of pv-migrate

**Homepage:** <https://github.com/utkuozdemir/pv-migrate>

## Maintainers

| Name | Email | URL |
| ---- | ------ | --- |
| Utku Özdemir | <utkuozdemir@gmail.com> | <https://utkuozdemir.org> |

## Source Code

* <https://github.com/utkuozdemir/pv-migrate>

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| rclone.affinity | object | `{}` | Rclone pod affinity |
| rclone.backoffLimit | int | `0` |  |
| rclone.command | string | `""` | Full Rclone command |
| rclone.config | string | `""` | The rclone config content |
| rclone.configMount | bool | `false` | Mount rclone config into the Rclone pod |
| rclone.configMountPath | string | `"/etc/rclone/rclone.conf"` | The path to mount the rclone config |
| rclone.enabled | bool | `false` | Enable creation of Rclone job |
| rclone.extraArgs | string | `""` | Extra args to be appended to the rclone command. Setting this might cause the tool to not function properly. |
| rclone.image.pullPolicy | string | `"IfNotPresent"` | Rclone image pull policy |
| rclone.image.repository | string | `"docker.io/utkuozdemir/pv-migrate-rclone"` | Rclone image repository |
| rclone.image.tag | string | `"latest"` | Rclone image tag (overridden at runtime by pv-migrate to match the CLI version) |
| rclone.imagePullSecrets | list | `[]` | Rclone image pull secrets |
| rclone.jobAnnotations | object | `{}` | Rclone job annotations |
| rclone.jobLabels | object | `{}` | Rclone job labels |
| rclone.maxRetries | int | `3` | Number of retries to run rclone command |
| rclone.metadataBase64 | string | `""` | Base64-encoded metadata YAML to upload after successful sync (set by pv-migrate) |
| rclone.metadataRemotePath | string | `""` | Remote path for the metadata file (set by pv-migrate) |
| rclone.namespace | string | `""` | Namespace to run Rclone pod in |
| rclone.networkPolicy.enabled | bool | `true` | Create an allow-all network policy for the Rclone pod, so that it works in a default-deny namespace. pv-migrate turns this off on its own when it is not allowed to create network policies |
| rclone.nodeName | string | `""` | The node name to schedule Rclone pod on |
| rclone.nodeSelector | object | `{}` | Rclone node selector |
| rclone.podAnnotations | object | `{}` | Rclone pod annotations |
| rclone.podLabels | object | `{}` | Rclone pod labels |
| rclone.podSecurityContext | object | `{}` | Rclone pod security context |
| rclone.posixMetadataDirection | string | `""` | POSIX metadata action: "backup" or "restore" (set by pv-migrate) |
| rclone.posixMetadataLocalPath | string | `""` | Local volume path to read from or apply POSIX metadata to (set by pv-migrate) |
| rclone.posixMetadataNoChown | bool | `false` | Omit chown when applying POSIX metadata on restore (set by pv-migrate) |
| rclone.posixMetadataNonRoot | bool | `false` | Apply POSIX metadata in non-root mode on restore (set by pv-migrate) |
| rclone.posixMetadataRemotePath | string | `""` | Remote path for the POSIX metadata archive (set by pv-migrate) |
| rclone.pvcMounts | list | `[]` | PVC mounts into the Rclone pod. For examples, see [values.yaml](values.yaml) |
| rclone.resources | object | `{}` | Rclone pod resources |
| rclone.restartPolicy | string | `"Never"` |  |
| rclone.retryPeriodSeconds | int | `5` | Waiting time between retries |
| rclone.securityContext | object | `{}` | Rclone deployment security context |
| rclone.serviceAccount.annotations | object | `{}` | Rclone service account annotations |
| rclone.serviceAccount.create | bool | `true` | Create a service account for Rclone |
| rclone.serviceAccount.name | string | `""` | Rclone service account name to use |
| rclone.tolerations | list | see [values.yaml](values.yaml) | Rclone pod tolerations |
| rclone.ttlSecondsAfterFinished | string | `nil` | Seconds to keep the Job and its pod after completion/failure. Unset by default (Kubernetes decides). |
| rsync.affinity | object | `{}` | Rsync pod affinity |
| rsync.backoffLimit | int | `0` |  |
| rsync.command | string | `""` | Full Rsync command and flags |
| rsync.enabled | bool | `false` | Enable creation of Rsync job |
| rsync.extraArgs | string | `""` | Extra args to be appended to the rsync command. Setting this might cause the tool to not function properly. |
| rsync.image.pullPolicy | string | `"IfNotPresent"` | Rsync image pull policy |
| rsync.image.repository | string | `"docker.io/utkuozdemir/pv-migrate-rsync"` | Rsync image repository |
| rsync.image.tag | string | `"latest"` | Rsync image tag (overridden at runtime by pv-migrate to match the CLI version) |
| rsync.imagePullSecrets | list | `[]` | Rsync image pull secrets |
| rsync.jobAnnotations | object | `{}` | Rsync job annotations |
| rsync.jobLabels | object | `{}` | Rsync job labels |
| rsync.knownHosts | string | `""` | The known_hosts file content |
| rsync.maxRetries | int | `10` | Number of retries to run rsync command |
| rsync.namespace | string | `""` | Namespace to run Rsync pod in |
| rsync.networkPolicy.enabled | bool | `true` | Create an allow-all network policy for the Rsync pod, so that it works in a default-deny namespace. pv-migrate turns this off on its own when it is not allowed to create network policies |
| rsync.nodeName | string | `""` | The node name to schedule Rsync pod on |
| rsync.nodeSelector | object | `{}` | Rsync node selector |
| rsync.podAnnotations | object | `{}` | Rsync pod annotations |
| rsync.podLabels | object | `{}` | Rsync pod labels |
| rsync.podSecurityContext | object | `{}` | Rsync pod security context |
| rsync.privateKey | string | `""` | The private key content |
| rsync.privateKeyMount | bool | `false` | Mount a private key into the Rsync pod |
| rsync.privateKeyMountPath | string | `"/tmp/id_mldsa44_ed25519"` | The path to mount the private key |
| rsync.pvcMounts | list | `[]` | PVC mounts into the Rsync pod. For examples, see [values.yaml](values.yaml) |
| rsync.resources | object | `{}` | Rsync pod resources |
| rsync.restartPolicy | string | `"Never"` |  |
| rsync.retryPeriodSeconds | int | `5` | Waiting time between retries |
| rsync.securityContext | object | `{}` | Rsync deployment security context |
| rsync.serviceAccount.annotations | object | `{}` | Rsync service account annotations |
| rsync.serviceAccount.create | bool | `true` | Create a service account for Rsync |
| rsync.serviceAccount.name | string | `""` | Rsync service account name to use |
| rsync.tolerations | list | see [values.yaml](values.yaml) | Rsync pod tolerations |
| rsync.ttlSecondsAfterFinished | string | `nil` | Seconds to keep the Job and its pod after completion/failure. Unset by default (Kubernetes decides). |
| sshd.affinity | object | `{}` | SSHD pod affinity |
| sshd.containerPort | int | `22` | SSHD container port (the port sshd listens on inside the container) |
| sshd.deploymentAnnotations | object | `{}` | SSHD deployment annotations |
| sshd.deploymentLabels | object | `{}` | SSHD deployment labels |
| sshd.enabled | bool | `false` | Enable SSHD server deployment |
| sshd.hostKey | string | `""` | The host private key content |
| sshd.image.pullPolicy | string | `"IfNotPresent"` | SSHD image pull policy |
| sshd.image.repository | string | `"docker.io/utkuozdemir/pv-migrate-sshd"` | SSHD image repository |
| sshd.image.tag | string | `"latest"` | SSHD image tag (overridden at runtime by pv-migrate to match the CLI version) |
| sshd.imagePullSecrets | list | `[]` | SSHD image pull secrets |
| sshd.knownHosts | string | `""` | The known_hosts file content (used by the local strategy) |
| sshd.namespace | string | `""` | Namespace to run SSHD pod in |
| sshd.networkPolicy.enabled | bool | `true` | Create an allow-all network policy for the SSHD pod, so that it works in a default-deny namespace. pv-migrate turns this off on its own when it is not allowed to create network policies |
| sshd.nodeName | string | `""` | The node name to schedule SSHD pod on |
| sshd.nodeSelector | object | `{}` | SSHD node selector |
| sshd.podAnnotations | object | `{}` | SSHD pod annotations |
| sshd.podLabels | object | `{}` | SSHD pod labels |
| sshd.podSecurityContext | object | `{}` | SSHD pod security context |
| sshd.privateKey | string | `""` | The private key content |
| sshd.privateKeyMount | bool | `false` | Mount a private key into the SSHD pod |
| sshd.privateKeyMountPath | string | `"/tmp/id_mldsa44_ed25519"` | The path to mount the private key |
| sshd.publicKey | string | `""` | The public key content |
| sshd.publicKeyMount | bool | `true` | Mount a public key into the SSHD pod |
| sshd.publicKeyMountPath | string | `"/root/.ssh/authorized_keys"` | The path to mount the public key |
| sshd.pvcMounts | list | `[]` | PVC mounts into the SSHD pod. For examples, see [values.yaml](values.yaml) |
| sshd.resources | object | `{}` | SSHD pod resources |
| sshd.securityContext | object | `{"capabilities":{"add":["SYS_CHROOT"]}}` | SSHD deployment security context |
| sshd.service.annotations | object | `{}` | SSHD service annotations |
| sshd.service.loadBalancerClass | string | `""` | SSHD service load balancer class |
| sshd.service.loadBalancerIP | string | `""` | SSHD service load balancer IP |
| sshd.service.nodePort | string | `nil` | SSHD service node port (only used when type is NodePort or LoadBalancer) |
| sshd.service.port | int | `22` | SSHD service port |
| sshd.service.type | string | `"ClusterIP"` | SSHD service type |
| sshd.serviceAccount.annotations | object | `{}` | SSHD service account annotations |
| sshd.serviceAccount.create | bool | `true` | Create a service account for SSHD |
| sshd.serviceAccount.name | string | `""` | SSHD service account name to use |
| sshd.tolerations | list | see [values.yaml](values.yaml) | SSHD pod tolerations |
