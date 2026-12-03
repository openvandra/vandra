FROM mcr.microsoft.com/playwright:v1.65.0-noble
WORKDIR /test
COPY package*.json ./
RUN npm ci --no-audit --no-fund
COPY firstLook.mjs local.mjs pair.mjs nodes.mjs relay.mjs relayPage.mjs share.mjs bridge.mjs exit.mjs handoff.mjs stun.mjs ./
