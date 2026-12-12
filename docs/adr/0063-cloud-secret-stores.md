# 0063 — AWS Secrets Manager and GCP Secret Manager stores

- Status: Accepted
- Date: 2026-12-13

## Context

ADR 0038 added secret stores with `vault` and `file`, and left AWS
Secrets Manager and GCP Secret Manager to the Secrets Store CSI driver
behind `file`. That needs the driver on every cluster, a volume per
secret, and a pod restart when a secret is added. Organizations on EKS or
GKE give their workloads a cloud identity anyway (IRSA or EKS Pod
Identity, Workload Identity Federation for GKE) and want Bloomery to read
the managers directly with it.

Both stores must behave like `vault`: built from the process environment
only, credentials fetched once at start-up and renewed before they
expire, no value caching in the store (the resolver of ADR 0038 does it),
`ErrNotFound` and `ErrForbidden` mapped, and values never logged or
quoted in errors.

## Decision

### Two builtin stores on the REST APIs, no cloud SDK

- `aws-secretsmanager` (`plugins/secrets-aws`) sends
  [GetSecretValue][aws-get] as a SigV4-signed JSON request (`X-Amz-Target:
  secretsmanager.GetSecretValue`) to `secretsmanager.<region>.amazonaws.com`
  ([endpoints][aws-endpoints]). Signing and the credential chain come
  from `minio-go/v7/pkg/signer` and `pkg/credentials`, which the `s3`
  artifact store already links.
- `gcp-secretmanager` (`plugins/secrets-gcp`) sends
  [`GET /v1/{name}:access`][gcp-access] with a bearer token from
  `golang.org/x/oauth2/google`'s Application Default Credentials;
  `x/oauth2` is already a dependency.

Measured on this tree (`go mod tidy`, `go list -m all`, a stripped
`go build -trimpath -ldflags='-s -w' ./cmd/bloomery` on darwin/arm64):

| | modules in the graph | go.sum lines | binary |
|---|---|---|---|
| before | 452 | 377 | 52,753,794 B |
| REST (this ADR), both stores complete | 452 (one new `require`: `cloud.google.com/go/compute/metadata`, indirect) | 379 (+2) | 53,009,890 B (+256 KB, +0.5%) |
| SDKs, only blank-imported (`aws-sdk-go-v2/config` + `service/secretsmanager`, `cloud.google.com/go/secretmanager/apiv1`) | 482 (+30: 3 direct, 27 indirect) | 432 (+55) | 54,097,074 B (+1.3 MB, +2.5%) |

The SDK row is a lower bound: it links the packages without calling
them. The GCP client also brings gRPC plumbing (`gax-go`, `s2a-go`,
`google.golang.org/api`, `genproto`, otelgrpc/otelhttp contrib) for one
unary call. The REST path is one HTTP call per store, and its two hard
parts, SigV4 and the credential chains, stay in maintained libraries.

### Credentials: each cloud's standard chain, from the environment

AWS, in the order the [SDK reference][aws-chain] lists them: access keys
in `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (with `AWS_SESSION_TOKEN`);
otherwise `minio-go`'s IAM provider, which takes IRSA web identity
(`AWS_ROLE_ARN` + `AWS_WEB_IDENTITY_TOKEN_FILE`, exchanged with STS
AssumeRoleWithWebIdentity, [IRSA][aws-irsa]), the container credentials
endpoint that EKS Pod Identity and ECS set up
(`AWS_CONTAINER_CREDENTIALS_FULL_URI`/`_RELATIVE_URI` with
`AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE`, [container
credentials][aws-container], [Pod Identity][aws-pod]) and the EC2
instance role through IMDSv2 ([IMDS][aws-imds]). Shared config profiles
and `credential_process` are not read: a server has a workload identity,
and running a configured process is not a store's business.

GCP: [Application Default Credentials][gcp-adc]:
`GOOGLE_APPLICATION_CREDENTIALS` (a service account key or a Workload
Identity Federation configuration), the gcloud ADC file, then the
metadata server, which on GKE is the [GKE metadata
server][gcp-wif] of Workload Identity Federation for GKE. The credentials'
project completes short paths.

Credentials are fetched when the store is built (failure stops the
process, as in ADR 0038) and reused until shortly before they expire.
When AWS refuses the credentials themselves (`ExpiredTokenException`,
`InvalidClientTokenId`, `UnrecognizedClientException`,
`InvalidSignatureException`) they are fetched again and the call is sent
once more, as `vault` does with a refused token. A GCP token is replaced
by `x/oauth2` before it expires; the token source keeps a context that
outlives start-up.

### Paths, versions and keys

- AWS: `path` is a secret name or ARN, optionally `?versionStage=<label>`
  or `?versionId=<id>` (one of them; the API requires both to name the
  same version when both are sent). The default is `AWSCURRENT`
  ([GetSecretValue][aws-get]); `AWSPREVIOUS`, `AWSPENDING` and custom
  labels work as [staging labels][aws-labels]. `Version` is the
  `VersionId`. Everything after the first `?` is read as these options,
  and an unknown option is refused.
- GCP: `path` is a resource name `projects/<p>/secrets/<s>` (with
  `locations/<l>/` for a regional secret, read through `endpoint`) or,
  with the store's project, `<s>`; either may end in `/versions/<v>`: a
  number, an [alias][gcp-alias] or `latest`, the default
  ([access][gcp-access-guide]). `Version` is the number that was read, so
  a rotation behind `latest` or an alias changes it. The payload's
  `dataCrc32c` is checked when present.
- `key`: both managers keep one opaque value per version. AWS recommends a
  JSON object for several values ([what's in a secret][aws-labels]), the
  shape ECS selects with `json-key` ([ECS][aws-ecs]). As in `file`,
  `key: ""` returns the value whole and a key reads a string field of a
  JSON object. The three stores share `secrets.JSONField` in
  `pkg/plugin/secrets`, whose errors never quote the value.

### Errors

AWS answers its errors with HTTP 400 and a `__type`
([GetSecretValue][aws-get], [common errors][aws-errors]):
`ResourceNotFoundException` (also an unknown stage or version id) maps to
`ErrNotFound`; `AccessDeniedException` and the credential refusals above
to `ErrForbidden`. GCP uses [HTTP status codes][gcp-errors]: 404 is
`ErrNotFound`, 403 and 401 are `ErrForbidden`. A response body that is
not the expected JSON is reported without its content.

## Consequences

- EKS and GKE deployments read secrets with the pod's identity; the CSI
  driver path through `file` keeps working.
- One new indirect module (`cloud.google.com/go/compute/metadata`, which
  `x/oauth2/google` imports) and +256 KB of binary for both stores.
- The AWS store depends on `minio-go`'s credential and signer packages
  (exported API, already pinned for `s3`); a change there shows in the
  store's tests, whose fake checks every SigV4 signature independently.
- Leases: neither manager issues them, so `ExpiresAt` stays zero.
  Renewing and revoking Vault leases, and rotation for out-of-process
  plugins without a restart, remain in the BACKLOG.
- Azure Key Vault still goes through the CSI driver and `file`.

## Alternatives considered

- **The official SDKs** (`aws-sdk-go-v2`, `cloud.google.com/go/secretmanager`):
  see the table; +30 modules and at least +1.3 MB for two read calls.
- **Hand-written SigV4 and token exchanges.** Less code to link, but
  re-implementing request signing, STS web identity, the Pod Identity
  agent, IMDSv2 and Google's external-account flows is where bugs and
  security issues live; the libraries are already in the build.
- **Placing the version in the key** (`key: password@AWSPREVIOUS`). `key`
  picks a field everywhere else; the version belongs to the path, as in
  Vault and in GCP's resource names.

[aws-get]: https://docs.aws.amazon.com/secretsmanager/latest/apireference/API_GetSecretValue.html
[aws-errors]: https://docs.aws.amazon.com/secretsmanager/latest/apireference/CommonErrors.html
[aws-labels]: https://docs.aws.amazon.com/secretsmanager/latest/userguide/whats-in-a-secret.html
[aws-ecs]: https://docs.aws.amazon.com/AmazonECS/latest/developerguide/secrets-envvar-secrets-manager.html
[aws-endpoints]: https://docs.aws.amazon.com/general/latest/gr/asm.html
[aws-chain]: https://docs.aws.amazon.com/sdkref/latest/guide/standardized-credentials.html
[aws-container]: https://docs.aws.amazon.com/sdkref/latest/guide/feature-container-credentials.html
[aws-imds]: https://docs.aws.amazon.com/sdkref/latest/guide/feature-imds-credentials.html
[aws-irsa]: https://docs.aws.amazon.com/eks/latest/userguide/iam-roles-for-service-accounts.html
[aws-pod]: https://docs.aws.amazon.com/eks/latest/userguide/pod-identities.html
[gcp-access]: https://docs.cloud.google.com/secret-manager/docs/reference/rest/v1/projects.secrets.versions/access
[gcp-access-guide]: https://docs.cloud.google.com/secret-manager/docs/access-secret-version
[gcp-alias]: https://docs.cloud.google.com/secret-manager/docs/assign-alias-to-secret-version
[gcp-adc]: https://docs.cloud.google.com/docs/authentication/application-default-credentials
[gcp-wif]: https://docs.cloud.google.com/kubernetes-engine/docs/concepts/workload-identity
[gcp-errors]: https://google.aip.dev/193
