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
	"strings"
	"time"

	"github.com/kardianos/service"
	"jarpilot/internal/upgradebackup"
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
	dataDir  string
	paths    Paths
	cfg      *Config
	hub      *Hub
	dialer   *Dialer
	httpSrv  *http.Server
	logFile  *os.File
	updater  *ServerUpdater
	accounts *accountStore
	// tlsCert is the certificate served on the listen port; nil for HTTP.
	tlsCert *tls.Certificate
	tlsNote string // how HTTPS was switched on, for the startup log
	// tlsError is why the files in the certs folder were not used.
	tlsError string
}

func NewProgram(dataDir string) *Program {
	return &Program{dataDir: dataDir, paths: NewPaths(dataDir)}
}

func (p *Program) Start(s service.Service) error {
	if err := p.setup(); err != nil {
		p.recordStartFailure(err)
		return err
	}
	go p.serve()
	return nil
}

// recordStartFailure writes why the Server did not start to server.log: run
// as a system service, the error printed on exit is seen by no one.
func (p *Program) recordStartFailure(err error) {
	f, openErr := os.OpenFile(p.paths.ServerLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if openErr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s 控制端启动失败: %v\n", time.Now().Format("2006/01/02 15:04:05"), err)
}

func (p *Program) setup() error {
	if err := p.paths.EnsureDirs(); err != nil {
		return err
	}
	if _, err := ApplyPendingRestore(p.dataDir); err != nil {
		log.Printf("应用暂存的控制端备份恢复失败，已改名为 %s.failed，继续使用现有数据: %v", pendingRestoreName, err)
	}
	cfg, err := LoadOrInitConfig(p.paths.Config())
	if err != nil {
		return err
	}
	if (cfg.TLSCertFile == "") != (cfg.TLSKeyFile == "") {
		return fmt.Errorf("TLS 配置必须同时提供 tls_cert_file 和 tls_key_file")
	}
	if isExternallyBound(cfg.ListenAddr) && cfg.UIPassword != "" {
		if err := validateAccountPassword(cfg.UIPassword); err != nil {
			return fmt.Errorf("非回环监听的 ui_password 无效: %w", err)
		}
	}
	accounts, err := openAccounts(p.paths.UsersFile(), cfg)
	if err != nil {
		return err
	}
	if cfg.UIPassword != "" || cfg.ViewerPassword != "" {
		cfg.UIPassword, cfg.ViewerPassword = "", ""
		if err := saveServerConfig(p.paths.Config(), cfg); err != nil {
			return fmt.Errorf("迁移面板密码失败: %w", err)
		}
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

	for _, origin := range cfg.AllowedOrigins {
		if !usableOrigin(origin) {
			log.Printf("server.yaml 的 allowed_origins 中 %q 无法使用：应写成浏览器地址栏里的“协议://主机:端口”，例如 http://10.0.0.5:9040，不带路径", origin)
		}
	}
	if err := p.setupTLS(cfg); err != nil {
		return err
	}
	p.cfg = cfg
	p.accounts = accounts
	p.hub = NewHub(cfg.Token, p.paths.NodesFile(), cfg.AllowedOrigins)
	dialTLS, err := dialTLSConfig(cfg)
	if err != nil {
		return fmt.Errorf("正向连接 TLS 配置无效: %w", err)
	}
	p.dialer = newDialer(p.hub, cfg.Token, p.paths.DialAgents(), cfg.DialAgents, dialTLS, cfg.DialTLS)
	p.updater = NewServerUpdater(p.dataDir, func() {
		_ = p.Stop(nil)
		os.Exit(0)
	})
	p.httpSrv = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           newHandler(p.hub, cfg, p.paths, p.dialer, accounts, p.updater),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if h, ok := p.httpSrv.Handler.(*handlerWithConsoles); ok {
		if p.tlsCert != nil {
			h.consoles.api.tlsExpires = certificateExpiry(*p.tlsCert)
		}
		h.consoles.api.tlsError = p.tlsError
	}
	return nil
}

// setupTLS finds the certificate to serve HTTPS with and checks it before
// the Server reports itself started. A certificate named in server.yaml must
// work, or the Server does not start. Files in the certs folder that do not
// work leave the Server on plain HTTP, as it was before they were put there,
// with the reason in the log and on the home page: a Server that does not
// start can only be fixed at the machine, and an upgrade would roll back
// without saying why.
func (p *Program) setupTLS(cfg *Config) error {
	certsDir := p.paths.CertsDir()
	if cfg.TLSCertFile != "" {
		if cert, _, _, err := findCertsPair(certsDir); cert != "" || err != nil {
			log.Printf("server.yaml 已设置 tls_cert_file，证书文件夹 %s 里的文件不使用；要改用文件夹里的证书，删掉 server.yaml 里的 tls_cert_file 和 tls_key_file 两行后重启控制端", certsDir)
		}
		pair, err := loadServerCertificate(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			return fmt.Errorf("无法启用 HTTPS：%w", err)
		}
		p.useCertificate(pair, cfg.TLSCertFile, cfg.TLSKeyFile, "（server.yaml 指定）")
		return nil
	}
	cert, key, ignored, err := findCertsPair(certsDir)
	if err == nil && cert != "" {
		var pair tls.Certificate
		if pair, err = loadServerCertificate(cert, key); err == nil {
			cfg.certsCert, cfg.certsKey = cert, key
			p.useCertificate(pair, cert, key, "")
			if len(ignored) > 0 {
				log.Printf("证书文件夹 %s 里的 %s 没有使用，使用的是 %s 和 %s。其中如有中间证书，要接在 %s 里本机证书的后面", certsDir, strings.Join(ignored, "、"), filepath.Base(cert), filepath.Base(key), filepath.Base(cert))
			}
		}
	}
	if err != nil {
		p.tlsError = err.Error()
		log.Printf("证书文件夹里的证书没有启用，控制端按 HTTP 运行：%v", err)
	}
	return nil
}

func (p *Program) useCertificate(pair tls.Certificate, certFile, keyFile, source string) {
	if warning := certificateWarning(pair, certFile, time.Now()); warning != "" {
		log.Printf("证书提醒：%s", warning)
	}
	p.tlsCert = &pair
	p.tlsNote = fmt.Sprintf("已启用 HTTPS%s，证书 %s，私钥 %s。同一端口仍接受 http:// 和 ws:// 的连接，已按 ws:// 接入的 Agent 不用改；浏览器用 http:// 打开页面会转到 https://", source, certFile, keyFile)
}

// listen binds the listen port; with a certificate it serves HTTPS and plain
// HTTP on it together.
func (p *Program) listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", p.httpSrv.Addr)
	if err != nil {
		return nil, err
	}
	if p.tlsCert == nil {
		return ln, nil
	}
	tlsCfg := p.httpSrv.TLSConfig.Clone()
	tlsCfg.Certificates = []tls.Certificate{*p.tlsCert}
	return newHTTPSListener(ln, tlsCfg), nil
}

func (p *Program) serve() {
	if h, ok := p.httpSrv.Handler.(*handlerWithConsoles); ok {
		defer h.consoles.api.dbProxy.Close()
		defer h.consoles.api.mcp.flush()
		stopBackground := make(chan struct{})
		defer close(stopBackground)
		h.consoles.api.startBackground(stopBackground)
	}
	log.Printf("jarpilot-server 启动，监听 %s，数据目录 %s", p.cfg.ListenAddr, p.dataDir)
	go upgradebackup.CleanOnStart()
	if p.tlsNote != "" {
		log.Print(p.tlsNote)
	} else if isExternallyBound(p.cfg.ListenAddr) && p.tlsError == "" {
		log.Printf("安全警告：当前监听未启用 TLS，管理密码和 Agent Token 将以明文传输；请仅用于可信内网，公网部署应启用 TLS：把证书（.crt）和私钥（.key）放进 %s 后重启控制端", p.paths.CertsDir())
	}
	// Bind before acknowledging an upgraded process as ready; the certificate
	// was checked in setup.
	ln, err := p.listen()
	if err != nil {
		log.Printf("HTTP 服务启动失败: %v", err)
		return
	}
	defer ln.Close()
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
		if h, ok := p.httpSrv.Handler.(*handlerWithConsoles); ok {
			h.consoles.Close()
			h.consoles.api.dbProxy.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.httpSrv.Shutdown(ctx)
	}
	if p.logFile != nil {
		_ = p.logFile.Close()
	}
	return nil
}
