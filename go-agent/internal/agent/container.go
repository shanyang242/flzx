package agent

import "os"

// InContainer reports whether the agent runs from the Docker image, which
// sets FLZX_AGENT_CONTAINER=1. There is no systemd in the container.
func InContainer() bool {
	return os.Getenv("FLZX_AGENT_CONTAINER") == "1"
}
