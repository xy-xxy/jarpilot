package cli

import (
	"fmt"

	"github.com/kardianos/service"
	"github.com/spf13/cobra"

	"jarpilot/internal/agent"
)

func newService() (service.Service, error) {
	return service.New(agent.NewProgram(dataDir), agent.ServiceConfig(dataDir))
}

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "注册 jarpilot-agent 为系统服务（开机自启）",
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := agent.NewPaths(dataDir)
		if err := paths.EnsureDirs(); err != nil {
			return err
		}
		if err := agent.WriteDefaultConfig(paths.AgentConfig()); err != nil {
			return err
		}
		svc, err := newService()
		if err != nil {
			return err
		}
		if err := svc.Install(); err != nil {
			return fmt.Errorf("注册系统服务失败（通常需要管理员/sudo 权限）: %w", err)
		}
		fmt.Printf("已注册系统服务 %s，数据目录: %s\n", agent.AgentServiceName, dataDir)
		fmt.Println("下一步: jarpilot-agent start")
		return nil
	},
}

var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "卸载 jarpilot-agent 系统服务",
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
}

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "启动 agent 系统服务",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := newService()
		if err != nil {
			return err
		}
		if err := svc.Start(); err != nil {
			return err
		}
		fmt.Println("agent 已启动")
		return nil
	},
}

var stopCmd = &cobra.Command{
	Use:   "stop",
	Short: "停止 agent 系统服务（受管服务会一并停止）",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := newService()
		if err != nil {
			return err
		}
		if err := svc.Stop(); err != nil {
			return err
		}
		fmt.Println("agent 已停止")
		return nil
	},
}

var restartCmd = &cobra.Command{
	Use:   "restart",
	Short: "重启 agent 系统服务",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := newService()
		if err != nil {
			return err
		}
		if err := svc.Restart(); err != nil {
			return err
		}
		fmt.Println("agent 已重启")
		return nil
	},
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "查看 agent 状态",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := newService()
		if err != nil {
			return err
		}
		st, err := svc.Status()
		svcState := "未知"
		if err == service.ErrNotInstalled {
			svcState = "未注册（jarpilot-agent install）"
		} else if err == nil {
			switch st {
			case service.StatusRunning:
				svcState = "运行中"
			case service.StatusStopped:
				svcState = "已停止"
			}
		}
		fmt.Printf("系统服务: %s\n", svcState)

		c, err := newClient()
		if err != nil {
			return err
		}
		var info map[string]any
		if err := c.do("GET", "/api/status", nil, &info); err != nil {
			fmt.Printf("本地 API: 不可达 (%v)\n", err)
			return nil
		}
		fmt.Printf("本地 API: %s\n", c.base)
		fmt.Printf("版本: %v  节点: %v  平台: %v/%v\n", info["version"], info["node_name"], info["os"], info["arch"])
		fmt.Printf("数据目录: %v  受管服务数: %v\n", info["data_dir"], info["services"])
		return nil
	},
}

var (
	joinToken          string
	joinJavaHome       string
	joinCtlListen      string
	joinTLSCAFile      string
	joinControlTLSCert string
	joinControlTLSKey  string
)

func init() {
	joinCmd.Flags().StringVar(&joinToken, "token", "", "控制端认证令牌（通过 jarpilot-server token 查看）")
	joinCmd.Flags().StringVar(&joinJavaHome, "java-home", "", "本机默认 JDK 目录（写入 agent 配置）")
	joinCmd.Flags().StringVar(&joinCtlListen, "control-listen", "", "正向连接监听地址（如 0.0.0.0:7720）；控制端可按 IP 拨号连本机")
	joinCmd.Flags().StringVar(&joinTLSCAFile, "tls-ca-file", "", "控制端 HTTPS/WSS 的 CA 文件（私有 CA 时使用）")
	joinCmd.Flags().StringVar(&joinControlTLSCert, "control-tls-cert-file", "", "正向控制监听 TLS 证书文件")
	joinCmd.Flags().StringVar(&joinControlTLSKey, "control-tls-key-file", "", "正向控制监听 TLS 私钥文件")
}

var joinCmd = &cobra.Command{
	Use:   "join <server地址>",
	Short: "配置控制端地址（如 ws://192.168.1.10:7700），重启 agent 后生效",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := agent.NewPaths(dataDir)
		if err := paths.EnsureDirs(); err != nil {
			return err
		}
		cfg, err := agent.LoadAgentConfig(paths.AgentConfig())
		if err != nil {
			return err
		}
		cfg.ServerURL = args[0]
		if joinToken != "" {
			cfg.Token = joinToken
		}
		if joinJavaHome != "" {
			cfg.JavaHome = joinJavaHome
		}
		if joinCtlListen != "" {
			cfg.ControlListen = joinCtlListen
		}
		if joinTLSCAFile != "" {
			cfg.TLSCAFile = joinTLSCAFile
		}
		if joinControlTLSCert != "" {
			cfg.ControlTLSCertFile = joinControlTLSCert
		}
		if joinControlTLSKey != "" {
			cfg.ControlTLSKeyFile = joinControlTLSKey
		}
		if err := agent.SaveAgentConfig(paths.AgentConfig(), cfg); err != nil {
			return err
		}
		fmt.Printf("已写入控制端配置: %s\n", agent.NormalizeServerURL(cfg.ServerURL))
		fmt.Println("执行 jarpilot-agent restart 使其生效")
		return nil
	},
}

var (
	listenToken string
	listenAllow []string
)

func init() {
	listenCmd.Flags().StringVar(&listenToken, "token", "", "控制端认证令牌")
	listenCmd.Flags().StringSliceVar(&listenAllow, "allow", nil, "来源 IP 白名单（控制端 IP 或 CIDR，可逗号分隔/多次），只接受列表内拨号；留空=不限")
}

var listenCmd = &cobra.Command{
	Use:   "listen <监听地址>",
	Short: "开启正向连接监听（控制端按 IP 拨号连本机），如 listen 0.0.0.0:7720 --token xxx --allow 192.168.1.10；重启后生效",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		paths := agent.NewPaths(dataDir)
		if err := paths.EnsureDirs(); err != nil {
			return err
		}
		cfg, err := agent.LoadAgentConfig(paths.AgentConfig())
		if err != nil {
			return err
		}
		cfg.ControlListen = args[0]
		if listenToken != "" {
			cfg.Token = listenToken
		}
		if len(listenAllow) > 0 {
			cfg.ControlAllow = listenAllow
		}
		if err := agent.SaveAgentConfig(paths.AgentConfig(), cfg); err != nil {
			return err
		}
		fmt.Printf("已开启正向连接监听: %s\n", args[0])
		if len(cfg.ControlAllow) > 0 {
			fmt.Printf("来源 IP 白名单: %v\n", cfg.ControlAllow)
		} else {
			fmt.Println("提示: 未设 --allow,任何能连上此端口且持有 token 者均可控制本机;建议配合防火墙或加白名单")
		}
		fmt.Println("控制端用该 IP:端口 添加拨号即可；执行 jarpilot-agent restart 生效")
		return nil
	},
}

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "运行 agent（前台调试用；系统服务模式由服务管理器调用）",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := newService()
		if err != nil {
			return err
		}
		return svc.Run()
	},
}
