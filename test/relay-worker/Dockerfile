# Runs apps/relay-worker in local workerd behind nginx, which stands in for
# Cloudflare's edge: it passes WebSockets through and sets CF-Connecting-IP
# to the client's address. The context carries the host-built Worker bundle.
FROM node:24-bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends nginx ca-certificates \
	&& rm -rf /var/lib/apt/lists/* && corepack enable
WORKDIR /src
COPY . .
RUN COREPACK_ENABLE_DOWNLOAD_PROMPT=0 pnpm install --no-frozen-lockfile
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY start.sh /start.sh
ENV CI=1 WRANGLER_SEND_METRICS=false
EXPOSE 8443
ENTRYPOINT ["/start.sh"]
