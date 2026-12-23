package handler

import (
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
)

func TestUpstreamReadiness(t *testing.T) {
	settings := []config.UplinkConfig{{Mode: "ro"}, {Mode: "full"}}
	now := time.Now()
	down := now.Add(-time.Minute)
	live := []uplink.Info{{Mode: "ro", Up: true, State: "up"}, {Mode: "full", State: "backoff", UnavailableSince: down}}
	if upstreamReady(settings, live) || !upstreamReady(settings[:1], live) || !upstreamReady(nil, nil) {
		t.Fatal("receive and transmit readiness conflated")
	}
	alarms := upstreamAlarms(now, settings, live)
	if len(alarms) != 1 || alarms[0].Start != down.Unix() {
		t.Fatal("alarm did not retain outage time")
	}
	live[1].Up = true
	live[1].State = "congested"
	if upstreamReady(settings, live) {
		t.Fatal("congested link reported healthy")
	}
	live[1].State = "up"
	if !upstreamReady(settings, live) || len(upstreamAlarms(now, settings, live)) != 0 {
		t.Fatal("failed to recover after login")
	}
}

func TestClientCapacity(t *testing.T) {
	ports := []listener.ListenerSnapshot{{Protocol: "tcp", Port: 14580, Type: "client", MaxClients: 10, OnlineClient: 10}}
	if clientCapacity(15, 10, false, ports) || clientCapacity(1, 1, false, nil) {
		t.Fatal("full port reported ready")
	}
	ports = append(ports, listener.ListenerSnapshot{Protocol: "tcp", Port: 14580, Type: "client"})
	if !clientCapacity(15, 10, false, ports) || !clientCapacity(0, 10, false, nil) {
		t.Fatal("spare capacity not recognised")
	}
	ports[0].RegionalFilter = true
	if clientCapacity(15, 10, true, ports) || clientCapacity(15, 0, true, nil) {
		t.Fatal("unrelated port masked regional outage")
	}
	ports[1].RegionalFilter = true
	if !clientCapacity(15, 10, true, ports) {
		t.Fatal("second regional port ignored")
	}
}
