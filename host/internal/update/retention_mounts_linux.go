package update

import (
	"errors"
	"os"
	"strings"
)

func retentionHostMountpoints() ([]string, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var out []string
	decode := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || !strings.HasPrefix(fields[4], "/") {
			return nil, errors.New("RETENTION_HOST_MOUNTINFO_INVALID")
		}
		out = append(out, decode.Replace(fields[4]))
	}
	return out, nil
}
