// Package updater keeps the privileged installer separate from the network
// agent. Only the local service can choose where to get or install a release.
package updater

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const socket = ".update.sock"

type Status struct {
	Mode            string `json:"mode"`
	Supported       bool   `json:"supported"`
	Version         string `json:"version"`
	Phase           string `json:"phase"`
	JobID           string `json:"jobId"`
	TargetVersion   string `json:"targetVersion"`
	PreviousVersion string `json:"previousVersion"`
	Message         string `json:"message"`
}

type request struct {
	Command      string `json:"command"`
	Version      string `json:"version"`
	Action       string `json:"action"`
	JobID        string `json:"jobId"`
	Tag          string `json:"tag"`
	InstallerSHA string `json:"installerSHA256"`
}

type reply struct {
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`
}

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	jobPattern     = regexp.MustCompile(`^[a-f0-9]{32}$`)
	digestPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func newer(target, current string) bool {
	if !versionPattern.MatchString(target) || !versionPattern.MatchString(current) {
		return false
	}
	a, b := strings.Split(target, "."), strings.Split(current, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Query always reports the running agent's own version. A replacement on
// disk is not proof that the new agent is alive or connected to the panel.
func Query(dir, version string, container bool, command string, data any) (Status, error) {
	version, _, _ = strings.Cut(version, " ")
	status := Status{Mode: "script", Phase: "idle", Version: version}
	if container {
		status.Mode = "docker"
	} else if dir == "" {
		status.Mode = "unknown"
	} else {
		var req request
		payload, err := json.Marshal(data)
		if err != nil || json.Unmarshal(payload, &req) != nil {
			return status, errors.New("升级参数无效")
		}
		req.Command, req.Version = command, version
		c, err := net.DialTimeout("unix", filepath.Join(dir, socket), time.Second)
		if err == nil {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			var res reply
			if json.NewEncoder(c).Encode(req) != nil || json.NewDecoder(io.LimitReader(c, 4096)).Decode(&res) != nil {
				return status, errors.New("未收到本机更新服务的答复")
			}
			if res.Error != "" {
				return status, errors.New(res.Error)
			}
			res.Status.Version = version
			return res.Status, nil
		}
	}
	if command != "AgentUpdateStatus" {
		return status, errors.New("当前节点未启用在线升级")
	}
	return status, nil
}

func decodeRequest(message []byte) (request, error) {
	var req request
	d := json.NewDecoder(bytes.NewReader(message))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
		return request{}, errors.New("无效的升级请求")
	}
	return req, nil
}
