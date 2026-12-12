# Services and Terraform modules

> **Status: draft.** Prices are Singapore (`ap-southeast-1`) list prices,
> checked 12 Dec 2026.

The cell runs many services, not one. Each service owns its own resources,
and no service can reach another's except through the paths declared here.
Reusable Terraform modules create every service, database instance and queue
from a
list of values per environment. The [base setup](base-setup.md) describes the
settings each module applies; this doc describes how they combine.

## Ownership rules

- **One owner per resource.** Every database, queue, secret, log group and
  internal route belongs to exactly one service. A database instance can be
  shared; the databases on it can't.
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
| `service` | ECR repository; task and execution roles; security group; log group; ECS service at zero tasks; ops and `migrate` task roles; empty secrets for its database users | Name, CPU and memory, container port, public routes, callers allowed, number of secret parts, which instance holds its database |
| `db-instance` | RDS instance, parameter group, KMS key, subnet group, security group, Postgres log export, `db-bootstrap` task role | Instance class, storage; the services placed on it come from their own values |
| `queue` | SQS queue and DLQ, queue policy, DLQ alarm | Consumer service, producer services, visibility timeout |
| `internal-routes` | Listener rule, target group and private DNS record on the shared internal ALB | Service, callers allowed |
| `public-routes` | Listener rules and target groups on the cell's one public ALB | Service, hostnames or paths |

Each environment's root holds the list and calls the modules with
`for_each`:

```hcl
services = {
  orders  = { cpu = 256, memory = 512, port = 8080, priority = 10,
              public_paths = ["/orders", "/orders/*"], callers = ["billing"],
              db_instance = "main" }
  billing = { cpu = 256, memory = 512, port = 8080, db_instance = "main" }
}

db_instances = {
  main = { instance_class = "db.t4g.small" }
}

queues = {
  billing-events = { consumer = "billing", producers = ["orders"] }
}
```

Modules take only the values a service needs today. A new setting is added to
a module when a service needs it, not before.

## Databases

Each service that stores data gets its own Postgres database, with its own
migration, app and ops users. Databases sit on RDS instances, and one
instance can hold several services' databases. The design allows any number
of instances, so no single instance has to carry every service: start with
few, and move a busy service to its own instance when it needs one.

On each database:

- `CONNECT` is revoked from `PUBLIC`, so a service's users can connect only to
  its own database, and nothing in one database is visible from another.
- The service's `migrate` task holds the migration user, which owns its
  schema and tables.

On each instance:

- Its own KMS key (about $1 a month), parameter group and security group.
  The group allows 5432 from the tasks of the services placed on it. It can't
  tell their databases apart; Postgres grants do that.
- One `db-bootstrap` task, the only reader of that instance's master secret.
  It creates the database and users of each service placed on the instance,
  writes each password into that service's secrets, and skips what already
  exists. Run it as an ops job after placing a new service on the instance.
  It is a small Go tool with its own image and repository, not part of any
  service, so no service holds a master password.
- Its endpoint name goes on the egress allow-list.

What sharing costs:

- One service's load slows the others on the instance. Watch each instance's
  CPU, connections and storage alarms, and split before they are close to the
  limit.
- A point-in-time restore restores the whole instance, so restoring one
  service's data means restoring to a new instance and copying that database
  back.
- Moving a service to another instance is a dump and restore, or logical
  replication for less downtime. The secret names stay the same; only the host
  inside them changes.

## Queues

One SQS standard queue per consumer, each with its own DLQ. The queue's
values list its producers, so the consumer, which owns the queue, declares
who may send to it. The consumer's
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
`<env>/db/<service>/<user>`, in the format Secrets Manager's rotation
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

## Optional: one way in, one way out

A team can choose to funnel all internet traffic through two edge services,
so the network itself, not only each service's code, limits who talks to the
internet. The modules support it through the same values; nothing else in
the design changes.

- **Ingress service.** Only it has public routes on the public ALB, and the
  ALB's security group sends only to its tasks. It checks and forwards each
  request to the right internal service through the internal ALB, with a
  signed caller identity like any other call. No other service is reachable
  from the internet even if someone adds a public route by mistake, because
  the ALB can't reach its tasks.
- **Egress service.** A forward proxy, the only service whose security group
  allows outbound 443 to the internet. Every other service sends its outbound
  HTTPS through it with `HTTPS_PROXY`. The proxy allows only listed host
  names, and can allow different ones per caller, so it also blocks
  connections to hard-coded IPs, which the DNS allow-list can't. Callers reach
  it through an internal Network Load Balancer, because an ALB doesn't pass
  the `CONNECT` requests a forward proxy needs.

What it costs:

- **AWS endpoints.** Without outbound 443, the other services can't reach
  AWS's public endpoints through NAT. ECS pulls images and ships logs from the
  task's own network interface, outside any proxy, so ECR (API and Docker)
  and CloudWatch Logs need interface VPC endpoints, about $19 a month each.
  The app's own AWS calls (Secrets Manager, SQS, STS) can go through the proxy
  or get endpoints too. S3 already has its free gateway endpoint.
- **Two more services to run.** Each is on every request's path in or out,
  so each runs at least two tasks across both zones, with its own alarms.
- **One more hop** on every external call and every incoming request.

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
