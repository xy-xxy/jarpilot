package main

import (
	"encoding/json"
	"fmt"
	"jarpilot/internal/version"
	"os"

	"github.com/kardianos/service"
	"github.com/spf13/cobra"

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
		Version:       version.Version,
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
				if cfg.UIPassword != "" {
					fmt.Printf("初始管理员密码: %s\n", cfg.UIPassword)
				}
				fmt.Println("请安全保存面板管理密码。非回环监听要求至少 16 位 ui_password；TLS 可选，明文 HTTP 仅建议用于可信内网。")
				fmt.Printf("启用 HTTPS：把证书（.crt）和私钥（.key）放进 %s，再启动或重启控制端。\n", paths.CertsDir())
				fmt.Println("本机反向代理方案请将 listen_addr 设为 127.0.0.1:7700，并在代理上启用 HTTPS。")
				return nil
			},
		},
		&cobra.Command{
			Use:   "backup <output.zip>",
			Short: "导出控制端数据备份（账号、角色、机器、分组、拨号与 server.yaml）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				out, err := os.OpenFile(args[0], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
				if err != nil {
					return err
				}
				files, err := server.WriteServerBackup(dataDir, out)
				if closeErr := out.Close(); err == nil {
					err = closeErr
				}
				if err != nil {
					_ = os.Remove(args[0])
					return err
				}
				fmt.Printf("已备份 %d 个文件到 %s：%v\n备份含 Agent token 与账号密码哈希，请按敏感资料保管。\n", len(files), args[0], files)
				return nil
			},
		},
		&cobra.Command{
			Use:   "restore <backup.zip>",
			Short: "从备份恢复控制端数据（请先停止 server）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				data, err := os.ReadFile(args[0])
				if err != nil {
					return err
				}
				restored, safety, err := server.RestoreServerBackup(dataDir, data)
				if err != nil {
					return err
				}
				fmt.Printf("已恢复 %v；恢复前的数据已保存到 %s。启动 server 后生效。\n", restored, safety)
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
	var resetUIPassword bool
	passwordCmd := &cobra.Command{
		Use: "ui-password [用户名]", Short: "查看初始密码，或重置账号密码（敏感信息）", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := server.NewPaths(dataDir)
			if err := paths.EnsureDirs(); err != nil {
				return err
			}
			username := "admin"
			if len(args) == 1 {
				username = args[0]
			}
			if _, err := os.Stat(paths.UsersFile()); err == nil {
				if !resetUIPassword {
					return fmt.Errorf("账号密码已按哈希保存，无法查看；使用 ui-password --reset [用户名] 重置")
				}
				password, err := server.ResetAccountPassword(paths.UsersFile(), username)
				if err != nil {
					return err
				}
				fmt.Printf("账号 %s 的新密码: %s\n请重启控制端，使新密码生效并清除旧登录会话。\n", username, password)
				return nil
			} else if !os.IsNotExist(err) {
				return err
			}
			if username != "admin" {
				return fmt.Errorf("初始化前只能查看管理员密码")
			}
			if resetUIPassword {
				password, err := server.ResetLegacyUIPassword(paths.Config())
				if err != nil {
					return err
				}
				fmt.Println(password)
				return nil
			}
			cfg, err := server.LoadOrInitConfig(paths.Config())
			if err != nil {
				return err
			}
			fmt.Println(cfg.UIPassword)
			return nil
		},
	}
	passwordCmd.Flags().BoolVar(&resetUIPassword, "reset", false, "生成新随机密码（运行中的服务需重启）")
	root.AddCommand(passwordCmd)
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
