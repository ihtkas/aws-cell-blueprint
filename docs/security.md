# Security

> **Status: draft.** Prices are Singapore (`ap-southeast-1`) list prices read
> from the AWS Price List API on 12 Dec 2026.

Guardrails and hardening on top of the [base setup](base-setup.md) and
[CI/CD](ci-cd.md). The app runs without anything here, so each section can be
added as its own enhancement.

## Enhancements

None of these are part of Phase 0. The order is a suggestion: cheap items, and
ones that could change something already built, come first.

| Order | Enhancement | Recommendation | Why at this point |
|---|---|---|---|
| 1 | R13: CERT-In log location | Ask counsel whether a copy in `ap-south-1` is needed | No build; the answer can change the region SCP |
| 2 | Account guardrails | Region-deny and protect-trail SCPs; organization trail; GuardDuty | Before partner data arrives |
| 3 | R9: load balancer only through Cloudflare | Authenticated origin pulls with our own certificate, checked by ALB mTLS | Closes a direct path to the app |
| 4 | R2: egress allow-list, VPC flow logs | Route 53 DNS Firewall allow-list; flow logs in prod | Limits where a compromised task can send data |
| 5 | Database credentials | Automatic rotation of the migration, app and ops passwords, with alternating users | Before the first prod ops job |
| 6 | R12: backups out of the blast radius | AWS Backup vault lock in compliance mode | When the database standby goes on (Phase 0B) |

## R2: egress allow-list

LLM prompts and ERP pulls are the only outbound flows. A NAT gateway
on its own lets any container reach any address. The allow-list stops lookups
of any other name, but it doesn't stop a connection to a hard-coded IP
address. Only Network Firewall enforces by IP and TLS name.

| Option | What it costs (ap-southeast-1) | Good for | Catch |
|---|---|---|---|
| Route 53 Resolver DNS Firewall | $0.60 per million queries + $0.0005 per listed domain a month: about $1/month | Allow-list of named destinations | Stops lookups by name, not a connection to a hard-coded IP |
| AWS Network Firewall | $0.395/hr per zone endpoint + $0.065/GB: about $288/month per zone | Only when a contract requires enforced egress filtering by IP and TLS name | Expensive at this size |

- **First step:** set DNS Firewall to block everything except an allow-list
  of exact names: the LLM API, partner ERPs, and the
  regional AWS endpoints the tasks use. Those are ECR API, ECR Docker under
  our own account ID, the ECR image-layer bucket, CloudWatch Logs, Secrets
  Manager, STS, KMS and SQS; each database instance's endpoint name, which Terraform
  knows after it creates the instance; and each internal service name, such
  as `orders.internal.example.com`. Without these the tasks can't find the
  databases or each other. If GuardDuty Runtime Monitoring is turned on, its
  names go on the list too. No `*.amazonaws.com` wildcard: it would also resolve
  any S3 bucket or API Gateway URL, including an attacker's. Flow logs (below)
  back it up.
- **CNAMEs:** the allow rule sets `TRUST_REDIRECTION_DOMAIN`. By default DNS
  Firewall checks every name in a CNAME chain, so an allowed API whose name
  points at a CDN hostname would hit the block-all rule. The trade-off: if a
  third party's DNS is taken over, its CNAME can point anywhere and still
  resolve. The stricter option is a separate rule for third-party names that
  inspects the chain, which means listing each vendor's CDN hostnames and
  updating them when the vendor changes CDN.
- **S3 endpoint policy:** the S3 gateway endpoint allows only our own buckets
  and the ECR image-layer bucket.
- **What's left open:** a compromised container can still reach a
  hard-coded IP address on port 443. Flow logs record it, but nothing blocks
  it until Network Firewall is added, or until the egress service in
  [Services](services.md#optional-one-way-in-one-way-out) is chosen. Any AWS
  service the app starts using needs its name added first.
- **Later:** add Network Firewall only if a bank's contract asks for it.

## VPC flow logs

One line per connection on each network interface, every 10 minutes at most:
source and destination IP and port, protocol, packets, bytes, start and end
time, and whether it was accepted or rejected. They hold no payload, URLs or
hostnames.

- **Prod:** on, to CloudWatch Logs in the same account for 180 days. They are
  audit evidence, and the only record of a connection to a hard-coded IP.
- **Staging:** off; turn on while debugging the allow-list.

## Account guardrails

SCPs on the organization from the [base setup](base-setup.md#r3-aws-accounts),
written in Terraform:

- Deny every region except `ap-southeast-1`. Start from AWS's example policy,
  whose exempt list covers global services such as IAM, Organizations, STS,
  billing, Budgets, Support, Health and CloudFront; a short list breaks them.
  SCPs don't apply to the management account, so its resources, Identity
  Center included, stay in `ap-southeast-1` by convention.
- Deny leaving the organization.
- Deny stopping, deleting or changing the organization CloudTrail.
- Deny turning off GuardDuty.

The org trail is what keeps a 180-day record of every API call; without it,
CloudTrail event history keeps 90 days. It writes to a bucket in the
management account, which runs
nothing else, so a compromised prod role can't reach it. The bucket is
versioned, and its policy lets only CloudTrail write and nobody delete.
GuardDuty is on in each account, and each account keeps its own findings.
AWS Config is left out; add it when an auditor asks for configuration
history.

## R9: load balancer only through Cloudflare

Without this, anyone who finds the load balancer's address can skip Cloudflare.
The base setup's prefix-list security group isn't enough on its own, because
every Cloudflare customer's traffic comes from those ranges. Turn on
authenticated origin pulls with a client certificate we issue, not
Cloudflare's shared one, and have the ALB check it in mTLS verify mode against
a trust store holding our CA. The other option is Cloudflare Tunnel, which
drops the public listener.

## Database credentials

RDS already rotates the master secret every 7 days. The migration, app and
ops passwords rotate with Secrets Manager's alternating-users strategy: it
keeps two database users per role and changes the one not in use. A task
reads its secret at start, and the user it read stays valid until the next
rotation, so running tasks keep working; a service reads the secret again
when a database login fails. A single-user rotation would break running
tasks. This is why each database user keeps its own secret, outside the
service's JSON sequence.

## R12: backups out of the blast radius

RDS point-in-time recovery lives in the prod account, where a compromised
prod role can delete it. An AWS Backup vault in compliance-mode vault lock
keeps its recovery points until they expire, and no one can delete them
earlier, root included. It doesn't help if the prod account itself is lost;
the copy to another account is future work.

## R13: CERT-In log location

A partner's CERT-In obligation says their logs must be kept in India for 180
days, but the region guardrail allows only `ap-southeast-1`. Counsel should
confirm whether a copy in `ap-south-1` is needed before the guardrail is
final.

## Future work

After the enhancements above, to keep the setup small:

- **Log archive account.** CloudTrail and flow logs move out of the
  management and workload accounts into an account that only stores logs.
- **Security account.** Admin for GuardDuty and Security Hub, with findings
  from every account in one place.
- **Backup copy to another account.** The RDS key is already customer-managed,
  so this adds the backup account to its key policy and turns on the copy.

## Decisions needed

- [ ] Add the egress allow-list early (recommended), or accept open NAT egress
      until a partner asks.
- [ ] Ask counsel whether CERT-In requires the partner's logs to also sit in
      India.
