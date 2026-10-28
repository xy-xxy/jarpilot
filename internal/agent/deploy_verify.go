package agent

import (
	"fmt"
	"time"
)

const deployStableWindow = 10 * time.Second

// waitForDeployment verifies the process launched after a JAR replacement.
// A configured health check is the readiness signal; without one, only a
// stable running process can be verified.
func waitForDeployment(sup *Supervisor, spec *ServiceSpec, previousRestarts int) error {
	deadline := time.Now().Add(30 * time.Second)
	if spec.HealthCheck != nil {
		grace := time.Duration(spec.HealthCheck.StartupGraceSeconds) * time.Second
		if grace < 10*time.Second {
			grace = 10 * time.Second
		}
		if grace > 4*time.Minute {
			grace = 4 * time.Minute
		}
		deadline = time.Now().Add(grace + time.Minute)
	}
	if spec.DeployTimeoutSeconds > 0 {
		deadline = time.Now().Add(time.Duration(spec.DeployTimeoutSeconds) * time.Second)
	}
	var pid int
	var runningSince time.Time
	for {
		status := sup.Status()
		if status.Restarts > previousRestarts {
			return fmt.Errorf("服务在验收期间发生自动重启: %s", status.LastError)
		}
		if status.State == StateFailed || status.State == StateBackoff || status.State == StateStopped {
			return fmt.Errorf("服务未稳定运行（%s）: %s", status.State, status.LastError)
		}
		if status.State == StateRunning && status.PID > 0 {
			if pid == 0 {
				pid, runningSince = status.PID, time.Now()
			} else if status.PID != pid {
				return fmt.Errorf("服务在验收期间更换了进程")
			}
			if spec.HealthCheck != nil && time.Since(runningSince) >= 2*time.Second {
				if checkHealth(spec.HealthCheck) {
					return nil
				}
			} else if time.Since(runningSince) >= deployStableWindow {
				return nil
			}
		}
		if time.Now().After(deadline) {
			if spec.HealthCheck != nil {
				return fmt.Errorf("等待健康检查通过超时（%s %s）", spec.HealthCheck.Type, spec.HealthCheck.Target)
			}
			return fmt.Errorf("等待服务稳定运行超时")
		}
		time.Sleep(500 * time.Millisecond)
	}
}
