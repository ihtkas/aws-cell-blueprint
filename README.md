# aws-cell-blueprint

> **Draft, work in progress.**

A blueprint for a small team running one secure, audit-ready AWS cell:

- ECS Fargate services in a single region, with Terraform for infrastructure.
- GitHub Actions deploys through OIDC, so no AWS keys are stored.
- An egress allow-list that is enforced.
- A two-person rule for prod deploys and prod scripts, on GitHub Team.
- Reviewed, least-privilege one-off jobs and backfills.
- A multi-account baseline built on Control Tower.

The first version is shaped by one concrete set of requirements: a Singapore
(`ap-southeast-1`) cell serving regulated partners. The patterns are meant to
carry over to other setups.

## Contents

- [Requirements and recommendations](docs/requirements-and-recommendations.md):
  what the design needs, the options considered with costs, and the decisions
  still open.

## License

[MIT](LICENSE)
