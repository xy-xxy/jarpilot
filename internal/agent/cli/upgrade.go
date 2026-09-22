package cli

import (
	"encoding/json"
	"os"

	"github.com/spf13/cobra"
	"jarpilot/internal/agent"
)

func init() {
	rootCmd.AddCommand(&cobra.Command{Use: "_agent-upgrade-probe", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return json.NewEncoder(os.Stdout).Encode(agent.CurrentAgentUpgradeProbe())
		},
	})
	var target, mode, parentIdentity string
	var parentPID int
	helper := &cobra.Command{Use: "_restart-agent", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return agent.RunAgentUpgradeHelper(target, dataDir, parentPID, mode, parentIdentity)
		},
	}
	helper.Flags().StringVar(&target, "target", "", "内部升级目标")
	helper.Flags().StringVar(&mode, "mode", "", "内部启动方式")
	helper.Flags().StringVar(&parentIdentity, "parent-identity", "", "内部父进程身份")
	helper.Flags().IntVar(&parentPID, "parent-pid", 0, "内部父进程 PID")
	rootCmd.AddCommand(helper)
}
