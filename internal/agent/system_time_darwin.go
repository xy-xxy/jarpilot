//go:build darwin

package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

func platformSetZone(zone string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/systemsetup", "-settimezone", zone).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemsetup -settimezone: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
