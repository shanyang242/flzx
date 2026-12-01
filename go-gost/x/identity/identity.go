// Package identity holds the agent's installation names and environment helpers.
package identity

import (
	"os"
	"path/filepath"
)

const AgentName = "flzx-agent"

func Env(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	if fallback == "" {
		return ""
	}
	return os.Getenv(fallback)
}

// Following the running executable preserves its service, kernels, spool and rollback file.
func installation(executable string) (dir, binary, service string) {
	switch filepath.Base(executable) {
	case AgentName:
		return filepath.Dir(executable), executable, filepath.Base(executable)
	default:
		return "/etc/flzx-agent", "/etc/flzx-agent/flzx-agent", AgentName
	}
}

func DataDir() string {
	executable, _ := os.Executable()
	dir, _, _ := installation(executable)
	return dir
}

func BinaryPath() string {
	executable, _ := os.Executable()
	_, binary, _ := installation(executable)
	return binary
}
