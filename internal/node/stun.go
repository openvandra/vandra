package node

// publicSTUN are STUN servers anyone may ask, so that a Node learns its
// address beyond its NAT even when no Relay answers STUN, as one behind a
// proxy that carries only TCP.
var publicSTUN = []string{"stun.cloudflare.com:3478"}
