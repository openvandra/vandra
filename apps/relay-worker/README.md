# Vandra relay on Cloudflare Workers

The Vandra relay, run as a Cloudflare Worker. Like `vandra relay`, it admits
only members of a Network, guests with a share or an invite, and devices
pairing with one Node, and forwards their end-to-end encrypted streams
without being able to read them.

Each Network gets a Durable Object of its own, named by the Network's id,
which holds that Network's sessions and its own Noise key. One more Durable
Object keeps the directory that the relay page's `/nearby` and `/reach`
lookups read.

## Deploy

With a Cloudflare account and this repository checked out:

```sh
pnpm install
cd apps/relay-worker
pnpm exec wrangler deploy
```

Or with the button, which forks the repository into your account and
deploys this directory:

[![Deploy to Cloudflare](https://deploy.workers.cloudflare.com/button)](https://deploy.workers.cloudflare.com/?url=https://github.com/openvandra/vandra/tree/main/apps/relay-worker)

Variables, in `wrangler.jsonc` or the dashboard:

- `DISCOVERY`: `on` lets Nodes list themselves here and web pages find
  them with `/nearby` and `/reach`.
- `DISCOVERY_PAGE`: the web page at which devices pair through this relay,
  an http or https URL; its origin may read the lookups.
- `DISCOVERY_ORIGINS`: other page origins that may read them, separated by
  commas; https://app.vandra.live by default.
- `DISCOVERY_SAME_NETWORK`: which devices count as nearby: `address` (the
  default), `address-or-ipv6-64` or `private`.
- `NETWORKS`: if set, the only Networks served, as hex ids separated by
  commas.

`https://vandra-relay.<subdomain>.workers.dev/healthz` answers once the relay
is up.

## Use it from a Node

```sh
vandra node --relay wss://vandra-relay.<subdomain>.workers.dev/
```

The Node adds its Network's id to the URL itself.

## Free plan

It runs on the Workers Free plan, whose daily limits on requests and Durable
Object time bound how many sessions it can carry each day; every relayed
message is Durable Object work.

## Test

`pnpm test` runs the Worker in local workerd.
