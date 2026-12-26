package ws

import "strings"

// AgentUpdateStatus is sent both in metrics and in command replies. The
// updater owns the job state, so a panel restart needs no database migration.
type AgentUpdateStatus struct {
	Mode            string `json:"mode"`
	Supported       bool   `json:"supported"`
	Version         string `json:"version"`
	Phase           string `json:"phase"`
	JobID           string `json:"jobId"`
	TargetVersion   string `json:"targetVersion"`
	PreviousVersion string `json:"previousVersion"`
	Message         string `json:"message"`
}

// The handshake is the version of the running agent, not of a staged update.
// An old agent never implicitly gains update capability from its OS name.
func LegacyAgentStatus(version string) AgentUpdateStatus {
	v, platform, _ := strings.Cut(version, " ")
	status := AgentUpdateStatus{Version: v, Phase: "idle", Mode: "unknown"}
	if strings.HasPrefix(platform, "(docker/") {
		status.Mode = "docker"
	}
	return status
}

func (n *nodeSession) recordAgentStatus(report *AgentUpdateStatus) bool {
	n.update = LegacyAgentStatus(n.version)
	if report == nil || report.Version != n.update.Version || n.update.Mode == "docker" ||
		(report.Mode != "script" && report.Mode != "docker") ||
		len(report.Phase) > 24 || len(report.JobID) > 32 || len(report.Message) > 1024 ||
		len(report.PreviousVersion) > 128 || len(report.TargetVersion) > 128 {
		return false
	}
	n.update = *report
	n.update.Supported = report.Supported && report.Mode == "script"
	return true
}

// AgentStatus returns only the current connection's report. No fan-out of
// WebSocket commands is needed when a dashboard polls the fleet.
func (s *Server) AgentStatus(id int64) (AgentUpdateStatus, bool) {
	if s == nil {
		return AgentUpdateStatus{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := s.nodes[id]
	if n == nil {
		return AgentUpdateStatus{}, false
	}
	if n.update.Mode == "" {
		return LegacyAgentStatus(n.version), true
	}
	return n.update, true
}
