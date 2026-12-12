# aws-cell-blueprint

> **Draft, work in progress.**

A blueprint for a small team running one secure, audit-ready AWS cell:

- ECS Fargate services in a single region, with Terraform for infrastructure.
- GitHub Actions deploys through OIDC, so no AWS keys are stored.
- An egress allow-list that is enforced.
- A two-person rule for prod deploys and prod scripts, on GitHub Team.
- Reviewed, least-privilege one-off jobs and backfills.
- A three-account baseline on AWS Organizations, in Terraform.

The first version is shaped by one concrete set of requirements: a Singapore
(`ap-southeast-1`) cell serving regulated partners. The patterns are meant to
carry over to other setups.

## Contents

- [Base setup](docs/base-setup.md): accounts, network, load balancer and
  state; the full list of services, and the pieces still missing.
- [Services and modules](docs/services.md): many services with a strict
  split, built from reusable Terraform modules; databases, queues and calls
  between services.
- [CI/CD](docs/ci-cd.md): OIDC roles, the deploy pipeline, the prod approval
  on GitHub Team, one-off jobs, and how the automation is tested.
- [Security](docs/security.md): egress allow-list, guardrails, origin lock,
  database access, backups.
- [Build](docs/build.md): how the code is laid out, its names and
  conventions, and how the Terraform roots are applied.

## License

[MIT](LICENSE)
