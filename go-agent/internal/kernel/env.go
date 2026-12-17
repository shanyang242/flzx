package kernel

import "os"

var allowedChildEnvKeys = []string{
	"PATH",
	"HOME",
	"USER",
	"LANG",
	"LC_ALL",
	"TZ",
	"TMPDIR",
	"TERM",
	"SYSTEMROOT",
	"COMSPEC",
	"TEMP",
	"TMP",
}

// childProcessEnv returns a minimal environment for managed child processes
// (realm, nft) so parent secrets such as FLZX_AGENT_SECRET never leak.
func childProcessEnv() []string {
	env := make([]string, 0, len(allowedChildEnvKeys))
	for _, key := range allowedChildEnvKeys {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	return env
}
