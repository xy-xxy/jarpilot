package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"jarpilot/internal/agent"
)

var svcCmd = &cobra.Command{
	Use:   "svc",
	Short: "管理本机受管的 jar 服务",
}

var (
	addLabel      string
	addJar        string
	addJavaHome   string
	addJvmOpts    string
	addArgs       string
	addWorkdir    string
	addEnv        []string
	addAutoStart  bool
	addDependsOn  []string
	addNoRestart  bool
	addMaxRetries int
	addBackoff    int
	addCheck      string
	addGrace      int
	addStart      bool
)

var svcAddCmd = &cobra.Command{
	Use:   "add <name>",
	Short: "注册一个 jar 服务",
	Example: `  jarpilot-agent svc add order-api --jar /apps/order-api.jar --check 8080 --start
  jarpilot-agent svc add user-api --jar /apps/user-api.jar \
      --jvm-opts "-Xms256m -Xmx1g" --args "--spring.profiles.active=prod" \
      --env TZ=Asia/Shanghai --check http://127.0.0.1:8081/actuator/health`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if addJar == "" {
			return fmt.Errorf("必须指定 --jar")
		}
		jar, err := filepath.Abs(addJar)
		if err != nil {
			return err
		}
		spec := &agent.ServiceSpec{
			Name:      args[0],
			Label:     addLabel,
			JarPath:   jar,
			JavaHome:  addJavaHome,
			JvmOpts:   strings.Fields(addJvmOpts),
			Args:      strings.Fields(addArgs),
			WorkDir:   addWorkdir,
			AutoStart: addAutoStart,
			DependsOn: append([]string(nil), addDependsOn...),
			Restart: agent.RestartPolicy{
				Enabled:        !addNoRestart,
				MaxRetries:     addMaxRetries,
				BackoffSeconds: addBackoff,
			},
		}
		if len(addEnv) > 0 {
			spec.Env = map[string]string{}
			for _, kv := range addEnv {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return fmt.Errorf("--env 格式应为 KEY=VALUE: %q", kv)
				}
				spec.Env[k] = v
			}
		}
		if addCheck != "" {
			typ := "tcp"
			if strings.HasPrefix(addCheck, "http://") || strings.HasPrefix(addCheck, "https://") {
				typ = "http"
			}
			spec.HealthCheck = &agent.HealthCheck{Type: typ, Target: addCheck, StartupGraceSeconds: addGrace}
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		if err := c.do("POST", "/api/services", spec, nil); err != nil {
			return err
		}
		fmt.Printf("已注册服务 %s (jar: %s)\n", spec.Name, jar)
		if addStart {
			if err := c.do("POST", "/api/services/"+spec.Name+"/start", nil, nil); err != nil {
				return err
			}
			fmt.Println("已启动")
		} else {
			fmt.Printf("启动: jarpilot-agent svc start %s\n", spec.Name)
		}
		return nil
	},
}

var svcListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "列出所有受管服务",
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		var list []agent.Status
		if err := c.do("GET", "/api/services", nil, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Println("暂无受管服务，用 jarpilot-agent svc add 注册")
			return nil
		}
		tw := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tSTATE\tPID\tUPTIME\tRESTARTS\tHEALTH\tJAR")
		for _, st := range list {
			pid := "-"
			if st.PID > 0 {
				pid = strconv.Itoa(st.PID)
			}
			health := "-"
			if st.Healthy != nil {
				if *st.Healthy {
					health = "ok"
				} else {
					health = "FAIL"
				}
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
				st.Name, st.State, pid, fmtUptime(st.UptimeSec), st.Restarts, health, st.Jar)
		}
		return tw.Flush()
	},
}

func fmtUptime(sec int64) string {
	if sec <= 0 {
		return "-"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm%ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

var svcStatusCmd = &cobra.Command{
	Use:   "status <name>",
	Short: "查看某个服务的详情",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		var out struct {
			Spec   agent.ServiceSpec `json:"spec"`
			Status agent.Status      `json:"status"`
		}
		if err := c.do("GET", "/api/services/"+args[0], nil, &out); err != nil {
			return err
		}
		st := out.Status
		fmt.Printf("名称:     %s\n", st.Name)
		fmt.Printf("状态:     %s\n", st.State)
		if st.PID > 0 {
			fmt.Printf("PID:      %d  (uptime %s)\n", st.PID, fmtUptime(st.UptimeSec))
		}
		if st.Healthy != nil {
			h := "ok"
			if !*st.Healthy {
				h = "FAIL"
			}
			fmt.Printf("健康检查: %s (%s %s)\n", h, out.Spec.HealthCheck.Type, out.Spec.HealthCheck.Target)
		}
		fmt.Printf("自动重启: %v  重启次数: %d\n", out.Spec.Restart.Enabled, st.Restarts)
		if st.LastError != "" {
			fmt.Printf("最近错误: %s\n", st.LastError)
		}
		specYaml, _ := yaml.Marshal(out.Spec)
		fmt.Printf("--- 定义 (%s) ---\n%s", agent.NewPaths(dataDir).ServiceSpec(st.Name), specYaml)
		return nil
	},
}

func svcActionCmd(action, short string) *cobra.Command {
	return &cobra.Command{
		Use:   action + " <name>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient()
			if err != nil {
				return err
			}
			if err := c.do("POST", "/api/services/"+args[0]+"/"+action, nil, nil); err != nil {
				return err
			}
			fmt.Printf("%s: %s 完成\n", args[0], short)
			return nil
		},
	}
}

var svcRmCmd = &cobra.Command{
	Use:     "rm <name>",
	Aliases: []string{"remove", "delete"},
	Short:   "移除服务（先停止；日志保留）",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		if err := c.do("DELETE", "/api/services/"+args[0], nil, nil); err != nil {
			return err
		}
		fmt.Printf("已移除服务 %s\n", args[0])
		return nil
	},
}

var logsLines int

var svcLogsCmd = &cobra.Command{
	Use:   "logs <name>",
	Short: "查看服务日志（尾部 N 行）",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		var out struct {
			Lines []string `json:"lines"`
		}
		if err := c.do("GET", fmt.Sprintf("/api/services/%s/logs?lines=%d", args[0], logsLines), nil, &out); err != nil {
			return err
		}
		for _, l := range out.Lines {
			fmt.Println(l)
		}
		return nil
	},
}

var applyFile string

var svcApplyCmd = &cobra.Command{
	Use:   "apply -f <spec.yaml>",
	Short: "以 yaml 文件新增/更新服务定义（更新在下次重启时生效）",
	RunE: func(cmd *cobra.Command, args []string) error {
		if applyFile == "" {
			return fmt.Errorf("必须指定 -f <spec.yaml>")
		}
		spec, err := agent.LoadServiceSpec(applyFile)
		if err != nil {
			return err
		}
		c, err := newClient()
		if err != nil {
			return err
		}
		var res map[string]string
		if err := c.do("PUT", "/api/services/"+spec.Name, spec, &res); err != nil {
			return err
		}
		if res["result"] == "created" {
			fmt.Printf("已创建服务 %s\n", spec.Name)
		} else {
			fmt.Printf("已更新服务 %s（运行中的进程在下次重启时使用新定义）\n", spec.Name)
		}
		return nil
	},
}

func init() {
	f := svcAddCmd.Flags()
	f.StringVar(&addLabel, "label", "", "中文名称/备注（仅展示用）")
	f.StringVar(&addJar, "jar", "", "jar 文件路径（必填）")
	f.StringVar(&addJavaHome, "java-home", "", "该服务专用 JDK 目录（默认用 agent 配置或 JAVA_HOME）")
	f.StringVar(&addJvmOpts, "jvm-opts", "", `JVM 参数，如 "-Xms256m -Xmx1g"`)
	f.StringVar(&addArgs, "args", "", "程序参数（java -jar xx.jar 之后的部分）")
	f.StringVar(&addWorkdir, "workdir", "", "工作目录（默认 jar 所在目录）")
	f.StringArrayVar(&addEnv, "env", nil, "环境变量 KEY=VALUE，可重复")
	f.BoolVar(&addAutoStart, "auto-start", true, "agent 启动时自动拉起")
	f.StringSliceVar(&addDependsOn, "depends-on", nil, "先启动的本机服务名，可重复或用逗号分隔")
	f.BoolVar(&addNoRestart, "no-restart", false, "进程退出后不自动重启")
	f.IntVar(&addMaxRetries, "max-retries", 10, "连续失败多少次后放弃（0=不限）")
	f.IntVar(&addBackoff, "backoff", 3, "重启退避基础秒数（指数递增，上限 60s）")
	f.StringVar(&addCheck, "check", "", `健康检查：端口(如 "8080")或 http URL`)
	f.IntVar(&addGrace, "grace", 10, "启动后多少秒开始健康检查")
	f.BoolVar(&addStart, "start", false, "注册后立即启动")

	svcLogsCmd.Flags().IntVarP(&logsLines, "lines", "n", 100, "显示行数")
	svcApplyCmd.Flags().StringVarP(&applyFile, "file", "f", "", "服务定义 yaml 文件")

	svcCmd.AddCommand(
		svcAddCmd, svcListCmd, svcStatusCmd,
		svcActionCmd("start", "启动"),
		svcActionCmd("stop", "停止"),
		svcActionCmd("restart", "重启"),
		svcRmCmd, svcLogsCmd, svcApplyCmd,
	)
}
