package agent

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/kardianos/service"
	"jarpilot/internal/upgradebackup"
)

const AgentServiceName = "jarpilot-agent"

func ServiceConfig(dataDir string) *service.Config {
	return &service.Config{
		Name:        AgentServiceName,
		DisplayName: "JarPilot Agent",
		Description: "JarPilot agent - supervises local Java jar services.",
		Arguments:   []string{"run", "--data-dir", dataDir},
		Option:      servicePreserveOptions(),
	}
}

type Program struct {
	dataDir       string
	paths         Paths
	mgr           *Manager
	httpSrv       *http.Server
	logFile       *os.File
	logOutput     io.Writer
	connector     *Connector
	dailyStop     chan struct{}
	loadedCfg     *AgentConfig
	ctlStop       chan struct{}
	apiListener   net.Listener
	ctlListener   net.Listener
	ctlWSListener net.Listener
	instanceLock  *os.File
}

func NewProgram(dataDir string) *Program {
	return &Program{dataDir: dataDir, paths: NewPaths(dataDir)}
}

func (p *Program) Start(s service.Service) error {
	if err := p.setup(); err != nil {
		return err
	}
	go p.serve()
	return nil
}

func (p *Program) setup() (err error) {
	if err := p.paths.EnsureDirs(); err != nil {
		return err
	}
	p.instanceLock, err = acquireAgentInstanceLock(filepath.Join(p.paths.Base, ".agent.lock"))
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if p.apiListener != nil {
				_ = p.apiListener.Close()
				p.apiListener = nil
			}
			if p.ctlListener != nil {
				_ = p.ctlListener.Close()
				p.ctlListener = nil
			}
			if p.ctlWSListener != nil {
				_ = p.ctlWSListener.Close()
				p.ctlWSListener = nil
			}
			if p.logFile != nil {
				_ = p.logFile.Close()
				p.logFile = nil
			}
			if p.logOutput != nil {
				log.SetOutput(p.logOutput)
			}
			_ = p.instanceLock.Close()
		}
	}()
	f, err := os.OpenFile(p.paths.AgentLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	p.logFile = f
	p.logOutput = log.Writer()
	if service.Interactive() {
		log.SetOutput(io.MultiWriter(os.Stdout, f))
	} else {
		log.SetOutput(f)
	}

	cleanupTempFiles(p.paths)

	cfg, err := LoadAgentConfig(p.paths.AgentConfig())
	if err != nil {
		return err
	}
	p.loadedCfg = cfg
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("Agent 配置无效: %w", err)
	}
	p.mgr = NewManager(cfg, p.paths)
	p.httpSrv = &http.Server{Addr: cfg.ListenAddr, Handler: NewAPI(p.mgr, cfg, p.dataDir)}

	// 需要反向连接或正向监听任一时，创建一个共享 Connector
	if cfg.ServerURL != "" || cfg.ControlListen != "" || cfg.ControlWSListen != "" {
		conn, err := NewConnector(cfg, p.mgr, p.paths)
		if err != nil {
			return err
		}
		p.connector = conn
		if cfg.TLSCAFile != "" {
			if _, err := conn.tlsConfig(); err != nil {
				return fmt.Errorf("tls_ca_file 无效: %w", err)
			}
		}
	} else {
		// No Connector to clean up after the last run.
		newResourceTuner(p.paths).recoverBallast()
	}
	p.apiListener, err = net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("本地 API 监听失败 %s: %w", cfg.ListenAddr, err)
	}
	if cfg.ControlListen != "" {
		p.ctlListener, err = p.connector.prepareControlListener(cfg.ControlListen)
		if err != nil {
			return err
		}
	}
	if cfg.ControlWSListen != "" {
		p.ctlWSListener, err = p.connector.prepareControlWSListener(cfg.ControlWSListen)
		if err != nil {
			return err
		}
	}
	if err := p.mgr.LoadAll(); err != nil {
		return err
	}
	if err := p.mgr.RecoverProcesses(); err != nil {
		return err
	}
	return nil
}

func (p *Program) serve() {
	log.Printf("jarpilot-agent %s 启动，数据目录 %s", Version, p.dataDir)
	go upgradebackup.CleanOnStart()
	p.dailyStop = make(chan struct{})
	go p.mgr.RunDailyRestarts(p.dailyStop)
	if p.ctlListener != nil && p.connector != nil {
		p.ctlStop = make(chan struct{})
		go p.connector.ServeControlListener(p.ctlListener, p.ctlStop)
	}
	if p.ctlWSListener != nil && p.connector != nil {
		if p.ctlStop == nil {
			p.ctlStop = make(chan struct{})
		}
		go p.connector.ServeControlWSListener(p.ctlWSListener, p.ctlStop)
	}
	go p.mgr.RunContainerReconcile(p.dailyStop)
	if p.connector != nil {
		go p.connector.RunNginxWatch(p.dailyStop)
	}
	p.mgr.StartAutoStart()
	if p.connector != nil && p.loadedCfg != nil && p.loadedCfg.ServerURL != "" {
		go p.connector.Run()
	}
	log.Printf("本地 API 监听 %s", p.apiListener.Addr())
	if err := p.httpSrv.Serve(p.apiListener); err != nil && err != http.ErrServerClosed {
		log.Printf("本地 API 启动失败: %v", err)
	}
}

func (p *Program) Stop(s service.Service) error {
	log.Printf("jarpilot-agent 停止中")
	if p.dailyStop != nil {
		close(p.dailyStop)
	}
	if p.ctlStop != nil {
		close(p.ctlStop)
	}
	if p.ctlListener != nil {
		_ = p.ctlListener.Close()
	}
	if p.ctlWSListener != nil {
		_ = p.ctlWSListener.Close()
	}
	if p.connector != nil {
		p.connector.pauseMachineReboot()
		p.connector.terminals.stopAll()
		// Connector.Stop only runs for Agents that dial the controller.
		p.connector.stopResourceTune(resourceTuneStopTimeout)
	}
	if p.connector != nil && p.loadedCfg != nil && p.loadedCfg.ServerURL != "" {
		p.connector.Stop()
	}
	if p.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.httpSrv.Shutdown(ctx)
	}
	if p.apiListener != nil {
		_ = p.apiListener.Close()
	}
	if p.mgr != nil && !p.mgr.UpgradeInProgress() {
		p.mgr.StopAll()
	}
	if p.logFile != nil {
		_ = p.logFile.Close()
	}
	if p.logOutput != nil {
		log.SetOutput(p.logOutput)
	}
	if p.instanceLock != nil {
		_ = p.instanceLock.Close()
	}
	return nil
}
