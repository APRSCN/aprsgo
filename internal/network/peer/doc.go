// Package peer implements APRS-IS core-peer links: server-to-server
// connections that exchange raw APRS packet lines (no login envelope),
// identified by the remote address. Each configured peer uses either UDP
// (connectionless datagrams) or TCP (a persistent stream), and a group may mix
// both.
//
// Loop-prevention rules:
//   - Traffic from core peers is delivered to local clients.
//   - Traffic from local clients is relayed to core peers.
//   - Traffic does NOT pass between peers and upstream uplinks.
//   - Peer traffic is never relayed to another peer.
package peer
