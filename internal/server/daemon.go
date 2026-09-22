package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/kardianos/service"
)

const ServerServiceName = "jarpilot-server"

func ServiceConfig(dataDir string) *service.Config {
	return &service.Config{
		Name:        ServerServiceName,
		DisplayName: "JarPilot Server",
		Description: "JarPilot control server - web console for managing jar services.",
		Arguments:   []string{"run", "--data-dir", dataDir},
	}
}

type Program struct {
	dataDir string
	paths   Paths
	cfg     *Config
	hub     *Hub
	dialer  *Dialer
	httpSrv *http.Server
	logFile *os.File
	updater *ServerUpdater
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

func (p *Program) setup() error {
	if err := p.paths.EnsureDirs(); err != nil {
		return err
	}
	cfg, err := LoadOrInitConfig(p.paths.Config())
	if err != nil {
		return err
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return fmt.Errorf("TLS 配置必须同时提供 tls_cert_file 和 tls_key_file")
	}
	f, err := os.OpenFile(p.paths.ServerLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	p.logFile = f
	if service.Interactive() {
		log.SetOutput(io.MultiWriter(os.Stdout, f))
	} else {
		log.SetOutput(f)
	}

	// 清理上次异常退出遗留的上传暂存
	if ents, err := os.ReadDir(p.paths.UploadsDir()); err == nil {
		for _, e := range ents {
			_ = os.Remove(filepath.Join(p.paths.UploadsDir(), e.Name()))
		}
	}

	p.cfg = cfg
	p.hub = NewHub(cfg.Token, p.paths.NodesFile(), cfg.AllowedOrigins)
	dialTLS, err := dialTLSConfig(cfg)
	if err != nil {
		return fmt.Errorf("正向连接 TLS 配置无效: %w", err)
	}
	p.dialer = NewDialer(p.hub, cfg.Token, p.paths.DialAgents(), cfg.DialAgents, dialTLS)
	p.updater = NewServerUpdater(p.dataDir, func() {
		_ = p.Stop(nil)
		os.Exit(0)
	})
	p.httpSrv = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           NewHandler(p.hub, cfg, p.paths, p.dialer, p.updater),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return nil
}

func (p *Program) serve() {
	log.Printf("jarpilot-server 启动，监听 %s，数据目录 %s", p.cfg.ListenAddr, p.dataDir)
	// Bind and validate TLS before acknowledging an upgraded process as ready.
	ln, err := net.Listen("tcp", p.httpSrv.Addr)
	if err != nil {
		log.Printf("HTTP 服务启动失败: %v", err)
		return
	}
	defer ln.Close()
	if p.cfg.TLSCertFile != "" || p.cfg.TLSKeyFile != "" {
		pair, err := tls.LoadX509KeyPair(p.cfg.TLSCertFile, p.cfg.TLSKeyFile)
		if err != nil {
			log.Printf("TLS 配置无效: %v", err)
			return
		}
		tlsCfg := p.httpSrv.TLSConfig.Clone()
		tlsCfg.Certificates = []tls.Certificate{pair}
		ln = tls.NewListener(ln, tlsCfg)
	}
	if err := p.updater.MarkReady(); err != nil {
		log.Printf("保存升级就绪状态失败: %v", err)
	}
	err = p.httpSrv.Serve(ln)
	if err != nil && err != http.ErrServerClosed {
		log.Printf("HTTP 服务启动失败: %v", err)
	}
}

func (p *Program) Stop(s service.Service) error {
	log.Printf("jarpilot-server 停止中")
	if p.httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.httpSrv.Shutdown(ctx)
	}
	if p.logFile != nil {
		_ = p.logFile.Close()
	}
	return nil
}
