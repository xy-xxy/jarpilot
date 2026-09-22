package cli

import (
	"github.com/spf13/cobra"

	"jarpilot/internal/agent"
	"jarpilot/internal/datadir"
)

var dataDir string

var rootCmd = &cobra.Command{
	Use:           "jarpilot-agent",
	Short:         "JarPilot agent - 本机 jar 服务管理",
	Version:       agent.Version,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if cmd.Name() == "_agent-upgrade-probe" {
			return nil
		}
		resolved, err := datadir.Resolve(dataDir)
		if err != nil {
			return err
		}
		dataDir = resolved
		return nil
	},
}

func Execute() error { return rootCmd.Execute() }

func init() {
	rootCmd.PersistentFlags().StringVar(&dataDir, "data-dir", agent.DefaultDataDir(),
		"数据目录（默认真实程序旁的 jarpilot-agent 文件夹，可用 JARPILOT_HOME 覆盖）")
	rootCmd.AddCommand(installCmd, uninstallCmd, startCmd, stopCmd, restartCmd, statusCmd, runCmd, joinCmd, listenCmd, svcCmd)
}
