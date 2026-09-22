package agent

import (
	"context"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/kardianos/service"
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
	dataDir      string
	paths        Paths
	mgr          *Manager
	httpSrv      *http.Server
	logFile      *os.File
	connector    *Connector
	dailyStop    chan struct{}
	loadedCfg    *AgentConfig
	ctlStop      chan struct{}
	instanceLock *os.File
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
			_ = p.instanceLock.Close()
		}
	}()
	f, err := os.OpenFile(p.paths.AgentLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	p.logFile = f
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
	p.mgr = NewManager(cfg, p.paths)
	if err := p.mgr.LoadAll(); err != nil {
		return err
	}
	if err := p.mgr.RecoverProcesses(); err != nil {
		return err
	}
	p.httpSrv = &http.Server{Addr: cfg.ListenAddr, Handler: NewAPI(p.mgr, cfg, p.dataDir)}

	// 需要反向连接或正向监听任一时，创建一个共享 Connector
	if cfg.ServerURL != "" || cfg.ControlListen != "" {
		conn, err := NewConnector(cfg, p.mgr, p.paths)
		if err != nil {
			return err
		}
		p.connector = conn
	}
	return nil
}

func (p *Program) serve() {
	log.Printf("jarpilot-agent %s 启动，数据目录 %s", Version, p.dataDir)
	p.dailyStop = make(chan struct{})
	go p.mgr.RunDailyRestarts(p.dailyStop)
	if p.loadedCfg != nil && p.loadedCfg.ControlListen != "" && p.connector != nil {
		p.ctlStop = make(chan struct{})
		go p.connector.StartControlListener(p.loadedCfg.ControlListen, p.ctlStop)
	}
	p.mgr.StartAutoStart()
	if p.connector != nil && p.loadedCfg != nil && p.loadedCfg.ServerURL != "" {
		go p.connector.Run()
	}
	log.Printf("本地 API 监听 %s", p.httpSrv.Addr)
	if err := p.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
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
	if p.connector != nil && p.loadedCfg != nil && p.loadedCfg.ServerURL != "" {
		p.connector.Stop()
	}
	if p.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.httpSrv.Shutdown(ctx)
	}
	if p.mgr != nil && !p.mgr.UpgradeInProgress() {
		p.mgr.StopAll()
	}
	if p.logFile != nil {
		_ = p.logFile.Close()
	}
	if p.instanceLock != nil {
		_ = p.instanceLock.Close()
	}
	return nil
}
