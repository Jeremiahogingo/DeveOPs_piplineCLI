# Amazon ECR publishing

The ECR integration publishes a locally built Docker image to an existing
Amazon Elastic Container Registry (ECR) private repository. It uses the AWS SDK
for Go v2 credential chain, Docker password-stdin authentication, strict
repository tag immutability, and a post-push digest lookup.

## Prerequisites

- Docker Engine or Docker Desktop is installed, the daemon is running, and
  Docker is available on `PATH`.
- The configured AWS region is valid.
- AWS credentials are configured through the standard SDK credential chain.
  Supported sources include environment credentials, shared AWS config and
  credentials files, IAM roles, and supported identity providers.
- The target private ECR repository already exists in the selected account and
  region, and its image tag mutability is set to exactly `IMMUTABLE`.
- The image has already been built locally using the same tag.

The CLI deliberately does not create ECR repositories or modify their settings.
This avoids silently making infrastructure changes or weakening an existing
repository's security configuration.

## Configuration

~~~yaml
aws:
  region: us-east-1
  profile: dev # optional shared AWS profile

ecr:
  repository: my-app
  push_timeout: 30m
~~~

`aws.profile` is optional. When omitted, the AWS SDK resolves credentials
through its normal provider chain. Explicit project YAML values never contain
access keys, secret keys, session tokens, or ECR passwords.

`ecr.push_timeout` defaults to 30 minutes. Override it for one invocation
with `--timeout`.

## Commands

Check local prerequisites:

~~~sh
devops doctor
~~~

Check Docker and AWS/ECR prerequisites:

~~~sh
devops doctor --aws
devops doctor --aws --env staging
~~~

Build an image and publish the same Git-derived tag:

~~~sh
devops build
devops publish
~~~

Use an explicit immutable release tag:

~~~sh
devops build --tag release-2026-12-14
devops publish --tag release-2026-12-14
~~~

`devops push` is an alias for `devops publish`. If `--tag` is omitted, the
command derives `git-<12-character-commit SHA>` in the same way as the build
command.

## Publish guarantees

1. The configured ECR repository is described and must exist.
2. The repository must use strict `IMMUTABLE` tag mutability. Repositories
   configured with mutable tags or mutability exclusions are rejected.
3. The tag is checked before Docker is invoked. If it already exists, publishing
   stops and asks for a new tag. ECR immutability also protects against a
   concurrent writer racing this preflight.
4. The local image must exist before it is retagged for the ECR repository.
5. ECR authorization data is decoded in memory. Docker receives the password
   over standard input; the password is never put in process arguments or logs.
6. Docker authentication uses a temporary, permission-restricted Docker config
   directory which is removed when the command exits. The user's normal Docker
   credential configuration is not overwritten or logged out.
7. After the push, the CLI calls ECR `DescribeImages` and validates the
   returned SHA-256 digest. The digest reference is consumed by `devops deploy` when creating an ECS
   task-definition revision.

The pre-push existence check is advisory; the repository's ECR immutability
setting is the authoritative protection against tag overwrite races. A failed
push or a timeout can leave an image in ECR even if the CLI could not complete
the final digest lookup. In that situation, inspect the tag in ECR before
retrying with a new tag.

## IAM permissions

The publishing identity needs these actions, scoped to the target repository
where AWS supports repository-level resource scoping:

- `ecr:DescribeRepositories`
- `ecr:DescribeImages`
- `ecr:GetAuthorizationToken` (resource `*`)
- `ecr:BatchCheckLayerAvailability`
- `ecr:InitiateLayerUpload`
- `ecr:UploadLayerPart`
- `ecr:CompleteLayerUpload`
- `ecr:PutImage`

Repository provisioning and tag-mutability changes are intentionally separate
administrative operations and are not required by the publish command.

The ECS deployment command resolves the tag again immediately before
registration and uses the returned digest reference in the new task definition.
See [ecs.md](ecs.md) for its behavior and IAM requirements.

## Troubleshooting

- **No AWS credentials:** configure an AWS profile, environment credentials,
  IAM role, or another supported SDK credential source. Never paste credentials
  into `devops.yaml`.
- **Repository not found:** verify `aws.region`, the active AWS profile/account,
  and `ecr.repository`.
- **Repository is mutable:** change the repository's image tag mutability to
  `IMMUTABLE` using your AWS administration workflow, then rerun
  `devops doctor --aws`.
- **Tag already exists:** use a new tag. The publish command never overwrites an
  existing immutable tag.
- **Local image missing:** run `devops build --tag <tag>` with the same tag
  before publishing.
