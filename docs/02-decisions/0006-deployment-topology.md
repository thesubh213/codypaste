# ADR-0006: Docker Compose on VMs; no Kubernetes at launch

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Platform
- **Related:** [deployment](../03-operations/deployment.md) · [stack § 7](../01-architecture/stack.md#7-trigger-based-scale-out) · NFR-MAINT-02, NFR-COST-04
- **Supersedes:** the report's "Kubernetes (EKS/GKE/AKS) + Terraform" launch topology

## Context

The report specifies Kubernetes for every microservice, with horizontal pod autoscaling, blue/green deployments, and Terraform. That is appropriate once you have many services, multiple teams, and a platform engineer.

At launch we have **one application deployable**, a managed database, and static assets on a CDN. Kubernetes would add a control plane (~$70–150/mo managed, more operationally), a YAML surface area, and significant cognitive load for a 2–4 person team — while the actual scaling need is "a second VM behind a load balancer".

## Decision

- **Compute:** 1–2 VMs running Docker Compose (app, runner, optional mailpit in dev), behind a managed load balancer or Cloudflare Tunnel.
- **Deploys:** immutable image tags, `docker compose up -d --no-deps app`, health-gated, with a one-command rollback to the previous tag.
- **TLS/CDN/WAF:** Cloudflare in front; origin only reachable through the tunnel.
- **IaC:** Compose files + a documented runbook + a provisioning script. Terraform only when VM count > 10.
- **Blue/green:** DNS or LB weight swap between two identical VMs at S2; canary by cookie at S3.
- **Promotion:** Kubernetes/Nomad only on the documented trigger.

## Options considered

| Option | Ops load | Cost/mo (idle) | Scaling | Verdict |
|---|---|---|---|---|
| **Compose on VMs** | Low | $12–48 per VM | Vertical, then N VMs + LB | **Chosen** |
| Managed K8s (EKS/GKE) | High (control plane, upgrades, IAM) | $70–150 + nodes | Excellent | Deferred |
| Nomad | Medium | VMs only | Good | Viable alternative at S3 |
| PaaS (Fly/Render/Railway) | Very low | Usage-based | Good | Good escape hatch; less control for WebSockets/runner |
| Serverless (Lambda/Workers) | Low | ~0 idle | Poor for long-lived WS and runners | Partial use only (webhooks, cron) |
| Bare metal + Ansible | Medium | Lowest | Good | Not needed at beta |

## Consequences

**Positive**

- One `docker compose up` reproduces production closely; onboarding is minutes.
- No control plane bill, no cluster upgrades, no CNI/IAM debugging.
- Long-lived WebSockets and a runner daemon are trivial to run; no ingress idiosyncrasies.
- Rollback is an image tag change, not a manifest apply.

**Negative / accepted**

- Horizontal scaling is manual at S1–S2 (alert-driven). Accepted: real growth is measurable and predictable, and a second VM is a 10-minute task.
- No built-in self-healing scheduler. Mitigated by `restart: unless-stopped`, healthchecks, and a watchdog alert.
- Secrets are file/env based (Docker secrets or a mounted env file), not a vault. Mitigated by encrypted disks, least-privilege deploy keys, and a rotation runbook.
- Multi-region later requires real orchestration or a repeatable "region stack" script.

**Neutral**

- Container images are already the deployment artifact, so a later move to K8s/Nomad reuses them.

## Verification

- Deploy from a clean VM to serving traffic in ≤ 30 minutes using only the runbook.
- Rollback ≤ 5 min ([NFR-MAINT-02](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).
- Beta bill contains no control-plane line item.
- Restart drill: kill the app container mid-session; clients reconnect and lose no acknowledged edits.

## Revisit if

- Two consecutive months at a capacity ceiling, or more than two deploy-related incidents in a quarter → managed K8s or Nomad.
- More than ~10 VMs → real orchestration and Terraform.
- Compliance requires a hardened, audited deployment platform.
