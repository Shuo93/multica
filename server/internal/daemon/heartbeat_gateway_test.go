package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// gatewayHeartbeatRequest is one POST /api/daemon/heartbeat body, in either
// form, with the gateway probe only the single form carries.
type gatewayHeartbeatRequest struct {
	RuntimeID       string                        `json:"runtime_id"`
	RuntimeIDs      []string                      `json:"runtime_ids"`
	Reason          string                        `json:"reason"`
	GatewayHealth   *protocol.DaemonGatewayHealth `json:"gateway_health"`
	RestartInstance *protocol.RestartInstance     `json:"restart_instance"`
}

// newGatewayHeartbeatServer records every heartbeat body. With old set, the
// server rejects the batch form the way a server that predates it does.
func newGatewayHeartbeatServer(t *testing.T, old bool) (func() []gatewayHeartbeatRequest, *httptest.Server) {
	t.Helper()

	var mu sync.Mutex
	var requests []gatewayHeartbeatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gatewayHeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if len(req.RuntimeIDs) == 0 {
			json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: req.RuntimeID, Status: "ok"})
			return
		}
		if old {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":"runtime_id is required"}`))
			return
		}
		resp := protocol.DaemonHeartbeatBatchResponse{Status: "ok"}
		for _, id := range req.RuntimeIDs {
			resp.Runtimes = append(resp.Runtimes, protocol.DaemonHeartbeatAckPayload{RuntimeID: id, Status: "ok"})
		}
		json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return func() []gatewayHeartbeatRequest {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requests)
	}, srv
}

// TestHeartbeatRoundSendsGatewayProbeInSingleForm: the batch form has no
// field for a runtime's gateway probe, so a runtime with one is heartbeated
// alone, probe included; the other runtimes still share one batch.
func TestHeartbeatRoundSendsGatewayProbeInSingleForm(t *testing.T) {
	t.Parallel()

	requests, srv := newGatewayHeartbeatServer(t, false)
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-codex", "rt-swarm")
	probe := &protocol.DaemonGatewayHealth{Unavailable: true, ObservedAt: time.Now()}
	d.jiuwenSwarmGatewayHealth = map[string]*protocol.DaemonGatewayHealth{"rt-swarm": probe}

	d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})

	got := requests()
	if len(got) != 2 {
		t.Fatalf("requests = %+v, want one single heartbeat and one batch", got)
	}
	single, batch := got[0], got[1]
	if len(single.RuntimeIDs) > 0 {
		single, batch = batch, single
	}
	if single.RuntimeID != "rt-swarm" || single.GatewayHealth == nil ||
		!single.GatewayHealth.Unavailable || !single.GatewayHealth.ObservedAt.Equal(probe.ObservedAt) {
		t.Fatalf("single heartbeat = %+v, want rt-swarm with its gateway probe", single)
	}
	if single.Reason != protocol.HeartbeatReasonWSDisconnected {
		t.Fatalf("single heartbeat reason = %q, want %q", single.Reason, protocol.HeartbeatReasonWSDisconnected)
	}
	if !slices.Equal(batch.RuntimeIDs, []string{"rt-codex"}) {
		t.Fatalf("batch = %+v, want rt-codex only", batch)
	}
}

// TestHeartbeatRoundFallbackKeepsGatewayProbe: against a server without the
// batch form every runtime is heartbeated alone, and the probe still rides
// along.
func TestHeartbeatRoundFallbackKeepsGatewayProbe(t *testing.T) {
	t.Parallel()

	requests, srv := newGatewayHeartbeatServer(t, true)
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-codex", "rt-swarm")
	d.jiuwenSwarmGatewayHealth = map[string]*protocol.DaemonGatewayHealth{
		"rt-swarm": {Unavailable: true, ObservedAt: time.Now()},
	}

	d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})

	var singles, probed int
	for _, req := range requests() {
		if len(req.RuntimeIDs) > 0 {
			continue
		}
		singles++
		if req.GatewayHealth != nil {
			if req.RuntimeID != "rt-swarm" || !req.GatewayHealth.Unavailable {
				t.Fatalf("heartbeat = %+v, want rt-swarm with its gateway probe", req)
			}
			probed++
		}
	}
	if singles != 2 || probed != 1 {
		t.Fatalf("%d single heartbeats carry %d gateway probes, want 2 and 1", singles, probed)
	}
}

// TestHeartbeatRoundCarriesRestartInstance: a runtime heartbeated alone for
// its gateway probe still reports the restart instance the server reads from
// every heartbeat to offer a restart.
func TestHeartbeatRoundCarriesRestartInstance(t *testing.T) {
	t.Parallel()

	requests, srv := newGatewayHeartbeatServer(t, false)
	d := newHeartbeatTestDaemon(srv.URL, 15*time.Second, "rt-codex", "rt-swarm")
	d.jiuwenSwarmGatewayHealth = map[string]*protocol.DaemonGatewayHealth{"rt-swarm": {Unavailable: true, ObservedAt: time.Now()}}
	d.bootID = strings.Repeat("a", 32)

	d.runHeartbeatRound(context.Background(), &heartbeatRoundState{interval: 15 * time.Second})

	var singles int
	for _, req := range requests() {
		if len(req.RuntimeIDs) > 0 {
			continue
		}
		singles++
		if req.RestartInstance == nil || req.RestartInstance.ID != d.bootID {
			t.Fatalf("single heartbeat = %+v, want restart instance %s", req, d.bootID)
		}
	}
	if singles != 1 {
		t.Fatalf("%d single heartbeats, want 1", singles)
	}
}
