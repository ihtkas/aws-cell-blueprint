# Services and Terraform modules

> **Status: draft.** Prices are Singapore (`ap-southeast-1`) list prices,
> checked 12 Dec 2026.

The cell runs many services, not one. Each service owns its own resources,
and no service can reach another's except through the paths declared here.
Reusable Terraform modules create every service, database and queue from a
list of values per environment. The [base setup](base-setup.md) describes the
settings each module applies; this doc describes how they combine.

## Ownership rules

- **One owner per resource.** Every database, queue, secret, log group and
  internal route belongs to exactly one service.
- **Data stays with its owner.** A service reaches another service's data
  only by calling that service, never through its database or queue.
- **Access is declared, never implied.** A service can call another service,
  send to a queue, or connect to a database only if the owner's values list
  it. Terraform turns each listing into a security group rule and an IAM
  statement, or, for a call, an entry in the callee's list of allowed
  callers, checked by the callee (see below). Nothing else opens a path.
- **Names carry the owner.** Resources are named `<env>-<service>-<name>`,
  A service's secrets are `<env>/apps/<service>-1`, `-2` and so on, and its
  task role reads only those and its own database users' secrets.

## Modules

| Module | Creates, per instance | Takes |
|---|---|---|
| `service` | ECR repository; task and execution roles; security group; log group; ECS service at zero tasks; ops task role; `migrate` and `db-bootstrap` task roles when it owns a database | Name, CPU and memory, container port, public routes, callers allowed, queues it sends to, number of secret parts |
| `database` | RDS instance, parameter group, KMS key, subnet group, security group, Postgres log export, empty secrets for its users | Owner service, other services sharing it as tenants, instance class, storage |
| `queue` | SQS queue and DLQ, queue policy, DLQ alarm | Consumer service, producer services, visibility timeout |
| `internal-routes` | Listener rule, target group and private DNS record on the shared internal ALB | Service, callers allowed |
| `public-routes` | Listener rules and target groups on the cell's one public ALB | Service, hostnames or paths |

Each environment's root holds the list and calls the modules with
`for_each`:

```hcl
services = {
  orders  = { cpu = 512, memory = 1024, port = 8080,
              public_paths = ["/orders/*"], callers = ["billing"],
              sends_to = ["billing-events"] }
  billing = { cpu = 256, memory = 512, port = 8080 }
}

databases = {
  orders  = { owner = "orders",  instance_class = "db.t4g.small" }
  billing = { owner = "billing", instance_class = "db.t4g.micro" }
}

queues = {
  billing-events = { consumer = "billing", producers = ["orders"] }
}
```

Modules take only the values a service needs today. A new setting is added to
a module when a service needs it, not before.

## Databases

One RDS instance per data owner: an app, or a use case shared by a few
services. Each instance gets its own KMS key (about $1 a month), its own
security group and its own users, created by that database's `db-bootstrap`
task.

- The owner runs its own `migrate` and `db-bootstrap` tasks and holds the
  migration user.
- A service sharing the database as a tenant gets its own app user, with
  grants on its own schema only.
- The database's security group allows 5432 only from the tasks of the
  services listed on it.
- Each database's endpoint name goes on the egress allow-list.

## Queues

One SQS standard queue per consumer, each with its own DLQ. The consumer's
task role may receive, delete and change visibility on it; each listed
producer's task role may only send. One service can consume several queues,
each listed separately.

## Secrets

Each service has one sequence of JSON secrets, not one secret per use:
`<env>/apps/<service>-1`, then `-2` and so on. A new part is added only when
the last one nears Secrets Manager's 64 KB limit per value, so most services
have one secret, at $0.40 a month.

- The task definition lists the part names in `SECRET_PARTS`.
- At start the service fetches them in one `BatchGetSecretValue` call with
  that list, merges the JSON objects into one, and uses the result.
- It refuses to start if a part is missing, isn't a JSON object, or repeats a
  key from another part.
- Passing the names avoids `ListSecrets`, which can't be limited to one
  service and would show every secret name in the account.
- A changed value takes effect when the service next starts; a deploy or
  `aws ecs update-service --force-new-deployment` restarts it.

Database users are the exception. Each keeps its own secret,
`<env>/db/<database>/<user>`, in the format Secrets Manager's rotation
expects, and the master secret stays with RDS. Merging them into the
sequence would rule out automatic rotation.

## Calls between services

One internal ALB per account carries every call between services:

- HTTPS on 443, with a wildcard ACM certificate for `*.internal.example.com`,
  validated by a DNS-only record in Cloudflare like the public one.
- One listener rule and target group per called service, matched by host,
  such as `orders.internal.example.com`. Any other host gets a 404.
- A Route 53 private hosted zone, `internal.example.com`, attached to the
  VPC, points each name at the ALB. The names resolve only inside the VPC, and
  nothing internal is published in Cloudflare.

It costs about $18 a month before traffic, plus $0.50 a month for the private
zone.

Security groups can't tell the ALB's targets apart: whoever may connect to
the ALB can send any host name. They still do two things:

- The ALB accepts 443 only from services that call at least one other
  service. A service that calls nothing can't reach it.
- A service's tasks accept traffic only from the ALBs in front of it, so no
  task can call another task directly.

Which caller may call which service is checked in the application. Each call
carries proof of the caller's IAM role, and the callee checks it against the
callers listed in its values:

1. The caller presigns an `sts:GetCallerIdentity` request with its task role,
   valid for a minute, with the callee's name in a signed header, and sends
   it in a request header.
2. The callee sends that request to STS and gets back the caller's role ARN.
   It accepts the call only if the role is a listed caller and the signed
   name is its own, so a token can't be replayed against another service.
3. The callee caches the answer until the token expires, so STS sees about
   one request per caller a minute.

No secrets are shared or rotated, any task may call `GetCallerIdentity`
without extra IAM rights, and STS is already on the allow-list. This is a
small Go package that every service uses for both sides.

The other way, a per-caller API key in Secrets Manager, is simpler to
write but adds a secret per pair of services to create and rotate.

## Images and deploys

Each service has its own ECR repository and image, built from its own path in
the repo. The build and deploy workflows take a service name; a change builds
and deploys only the services it touches, or the ones someone picks. See
[CI/CD](ci-cd.md#r4-to-r6-deploys-from-github-hosted-runners).

A repository per service keeps each service's images, scan findings, access
and lifecycle policy separate. The `service` module sets the lifecycle
policy, with a count per environment in the service's values:

- Staging keeps the newest 50 images. Branch builds pile up there, and only
  recent ones get deployed.
- Prod keeps the newest 100, so rollback by tag has history to go back to.

ECR's lifecycle rules don't know which image a service is running, so the
count must be high enough that a running image is never among those expired.
The numbers are starting points.

## What stays shared

One VPC, NAT gateway, public ALB, internal ALB, ECS cluster, SNS alert topic and
Terraform state per account. The DNS Firewall allow-list is per VPC, so it
can't differ by service; each service's security group still limits its
outbound ports.
