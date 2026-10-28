//go:build linux

package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func platformSetZone(zone string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "timedatectl", "set-timezone", zone).CombinedOutput()
	if err != nil {
		return fmt.Errorf("timedatectl set-timezone: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
