package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/kardianos/service"
	"github.com/spf13/cobra"

	"jarpilot/internal/agent"
	"jarpilot/internal/datadir"
	"jarpilot/internal/server"
)

var dataDir string

func newService() (service.Service, error) {
	return service.New(server.NewProgram(dataDir), server.ServiceConfig(dataDir))
}

func main() {
	root := &cobra.Command{
		Use:           "jarpilot-server",
		Short:         "JarPilot 控制端 - Web 面板统一管理各机器的 jar 服务",
		Version:       agent.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Probes and the helper use their own upgrade plan, not the CLI default.
			if cmd.Name() == "_upgrade-probe" || cmd.Name() == "_finish-upgrade" {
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
	root.PersistentFlags().StringVar(&dataDir, "data-dir", server.DefaultDataDir(),
		"数据目录（默认真实程序旁的 jarpilot-server 文件夹，可用 JARPILOT_SERVER_HOME 覆盖）")

	root.AddCommand(
		&cobra.Command{
			Use: "_upgrade-service-status", Hidden: true, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				status, err := server.UpgradeServiceStatus(dataDir)
				if err != nil {
					return err
				}
				fmt.Println(status)
				return nil
			},
		},
		&cobra.Command{
			Use: "_upgrade-probe", Hidden: true, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return json.NewEncoder(os.Stdout).Encode(server.CurrentUpgradeProbe())
			},
		},
		&cobra.Command{
			Use:   "install",
			Short: "注册 jarpilot-server 为系统服务（开机自启）",
			RunE: func(cmd *cobra.Command, args []string) error {
				paths := server.NewPaths(dataDir)
				if err := paths.EnsureDirs(); err != nil {
					return err
				}
				cfg, err := server.LoadOrInitConfig(paths.Config())
				if err != nil {
					return err
				}
				svc, err := newService()
				if err != nil {
					return err
				}
				if err := svc.Install(); err != nil {
					return fmt.Errorf("注册系统服务失败（通常需要管理员/sudo 权限）: %w", err)
				}
				fmt.Printf("已注册系统服务 %s，数据目录: %s\n", server.ServerServiceName, dataDir)
				fmt.Printf("监听地址: %s\nagent 接入令牌: %s\n", cfg.ListenAddr, cfg.Token)
				fmt.Println("下一步: jarpilot-server start，然后浏览器打开 http://<本机IP>:7700")
				return nil
			},
		},
		&cobra.Command{
			Use:   "uninstall",
			Short: "卸载系统服务",
			RunE: func(cmd *cobra.Command, args []string) error {
				svc, err := newService()
				if err != nil {
					return err
				}
				_ = svc.Stop()
				if err := svc.Uninstall(); err != nil {
					return err
				}
				fmt.Println("已卸载系统服务（数据目录未删除）")
				return nil
			},
		},
		&cobra.Command{
			Use:   "start",
			Short: "启动 server 系统服务",
			RunE: func(cmd *cobra.Command, args []string) error {
				svc, err := newService()
				if err != nil {
					return err
				}
				if err := svc.Start(); err != nil {
					return err
				}
				fmt.Println("server 已启动")
				return nil
			},
		},
		&cobra.Command{
			Use:   "stop",
			Short: "停止 server 系统服务",
			RunE: func(cmd *cobra.Command, args []string) error {
				svc, err := newService()
				if err != nil {
					return err
				}
				if err := svc.Stop(); err != nil {
					return err
				}
				fmt.Println("server 已停止")
				return nil
			},
		},
		&cobra.Command{
			Use:   "restart",
			Short: "重启 server 系统服务",
			RunE: func(cmd *cobra.Command, args []string) error {
				svc, err := newService()
				if err != nil {
					return err
				}
				if err := svc.Restart(); err != nil {
					return err
				}
				fmt.Println("server 已重启")
				return nil
			},
		},
		&cobra.Command{
			Use:   "token",
			Short: "显示 agent 接入令牌与监听地址",
			RunE: func(cmd *cobra.Command, args []string) error {
				paths := server.NewPaths(dataDir)
				if err := paths.EnsureDirs(); err != nil {
					return err
				}
				cfg, err := server.LoadOrInitConfig(paths.Config())
				if err != nil {
					return err
				}
				fmt.Printf("监听地址: %s\n接入令牌: %s\n", cfg.ListenAddr, cfg.Token)
				fmt.Printf("agent 接入命令: jarpilot-agent join ws://<server-IP>:7700 --token %s\n", cfg.Token)
				return nil
			},
		},
		&cobra.Command{
			Use:   "run",
			Short: "运行 server（前台调试用）",
			RunE: func(cmd *cobra.Command, args []string) error {
				svc, err := newService()
				if err != nil {
					return err
				}
				return svc.Run()
			},
		},
	)
	var planPath string
	finishUpgrade := &cobra.Command{
		Use: "_finish-upgrade", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return server.RunUpgradeHelper(planPath) },
	}
	finishUpgrade.Flags().StringVar(&planPath, "plan", "", "内部升级计划文件")
	root.AddCommand(finishUpgrade)

	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
