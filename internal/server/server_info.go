package server

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"runtime/metrics"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
	"jarpilot/internal/version"
)

// onlineWindow is how recently a console session must have made a request to
// count as online; an open console polls at least every 15 seconds.
const onlineWindow = 2 * time.Minute

func (a *apiServer) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	p := a.principalOf(r)
	nodes := a.visibleNodes(p, a.hub.Nodes())
	online := 0
	for _, n := range nodes {
		if n.Online {
			online++
		}
	}
	info := map[string]any{
		"sysinfo":        sysinfo.Collect(a.paths.Base),
		"version":        version.Version,
		"listen_addr":    a.cfg.ListenAddr,
		"data_dir":       a.paths.Base,
		"nodes":          len(nodes),
		"online":         online,
		"started_at":     a.startedAt.Format("2006-01-02 15:04:05"),
		"upgrade":        a.updater.Info(),
		"process_mem":    processMemory(),
		"transfer_limit": a.transfer.settings(),
	}
	if !a.tlsExpires.IsZero() {
		info["tls_expires_at"] = a.tlsExpires.Format(time.RFC3339)
		info["tls_cert_file"], _ = a.cfg.tlsFiles()
	}
	if a.tlsError != "" {
		info["tls_error"] = a.tlsError
	}
	if canManageAccounts(p.Role) && a.sessions != nil {
		info["online_users"], info["online_sessions"] = a.sessions.online(onlineWindow)
	}
	writeJSON(w, http.StatusOK, info)
}

// processMemory is the memory this process holds from the operating system.
func processMemory() uint64 {
	samples := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(samples)
	for _, sample := range samples {
		if sample.Value.Kind() != metrics.KindUint64 {
			return 0
		}
	}
	total, released := samples[0].Value.Uint64(), samples[1].Value.Uint64()
	if total < released {
		return 0
	}
	return total - released
}

// certificateExpiry is when the first of the certificates in use runs out.
func certificateExpiry(pair tls.Certificate) time.Time {
	var first time.Time
	for _, der := range pair.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		if first.IsZero() || cert.NotAfter.Before(first) {
			first = cert.NotAfter
		}
	}
	return first
}

func (a *apiServer) handleNodeSysInfo(w http.ResponseWriter, nodeID string) {
	asked := time.Now()
	data, err := a.hub.Call(nodeID, proto.ActionSysInfo, "", nil)
	if err == nil {
		data = withClockOffset(data, asked, time.Now())
	}
	a.writeAgentReply(w, nodeID, data, err, false)
}

// withClockOffset adds how far the Agent's clock is ahead of this server. The
// Agent stamped its reply somewhere between asked and received, so only a
// difference outside that interval is certain; a slow link reports zero.
func withClockOffset(data json.RawMessage, asked, received time.Time) json.RawMessage {
	var stamp struct {
		TimeMS int64 `json:"time_ms"`
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(data, &stamp) != nil || stamp.TimeMS <= 0 || json.Unmarshal(data, &fields) != nil {
		return data
	}
	offset := int64(0)
	if ahead := stamp.TimeMS - received.UnixMilli(); ahead > 0 {
		offset = ahead
	} else if behind := stamp.TimeMS - asked.UnixMilli(); behind < 0 {
		offset = behind
	}
	fields["clock_offset_ms"], _ = json.Marshal(offset)
	merged, err := json.Marshal(fields)
	if err != nil {
		return data
	}
	return merged
}
