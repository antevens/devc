package container

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// CreateVolume creates the Docker volume name with label, key=value. An
// existing volume of that name is kept as it is.
func CreateVolume(name, label string) error {
	out, err := exec.Command("docker", "volume", "create", "--label", label, name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker volume create %s: %w: %s", name, err, bytes.TrimSpace(out))
	}
	return nil
}

// Volumes returns the names of the Docker volumes with label, key=value.
func Volumes(label string) ([]string, error) {
	out, err := exec.Command("docker", "volume", "ls", "--quiet", "--filter", "label="+label).Output()
	if err != nil {
		return nil, fmt.Errorf("docker volume ls: %w", err)
	}
	return strings.Fields(string(out)), nil
}
