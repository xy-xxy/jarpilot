package agent

import (
	"encoding/json"
	"os"
	"runtime"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

// controlSession abstracts one established control connection. Transports
// (reverse WebSocket, forward/secure TCP) differ only in framing.
type controlSession struct {
	send  func(*proto.Message) error
	read  func() (*proto.Message, error) // nil message: skip (blank or malformed frame)
	close func()
	// files is the in-session file transfer client; nil when the transport
	// cannot carry file chunks, in which case Agents download over HTTP.
	files *controlFileClient
	// statusMu keeps each status snapshot and its send together, so a
	// periodic push that read the services earlier cannot land after (and
	// overwrite) the fresher status a change request pushes.
	statusMu sync.Mutex
}

// pushSessionStatus reads the services and sends them as one step per
// session; see controlSession.statusMu.
func (c *Connector) pushSessionStatus(s *controlSession) error {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	data, err := json.Marshal(c.mgr.List())
	if err != nil {
		return err
	}
	return s.send(&proto.Message{Type: proto.TypeStatus, Services: data})
}

// nodeInfo is the registration sent on every control connection.
func (c *Connector) nodeInfo(controlFiles bool) *proto.NodeInfo {
	if runtime.GOOS == "linux" && c.paths.Base != "" {
		_ = c.sysPkgMgr()
	}
	host, _ := os.Hostname()
	name := c.cfg.NodeName
	if name == "" {
		name = host
	}
	return &proto.NodeInfo{
		ID: c.nodeID, Name: name,
		OS: runtime.GOOS, Arch: runtime.GOARCH,
		Version: Version, DataDir: c.paths.Base, IP: localIP(),
		ControlFiles: controlFiles, TransferPause: controlFiles, EncryptedControl: controlFiles,
		PreserveUpgrade: true, AgentCompressedUpgrade: true, ExistingServices: true, ManagedProcesses: true,
		StartDependencies: true, WebBackups: true, WebDirectorySync: true, WebDirNotes: true, WebRollback: true,
		BackupDelete: true, BackupNotes: true, DBData: true, DBDataV2: true, DBTypes: dbTypes, SQLBatch: true, MachineReboot: true, RebootControl: true,
		FileManage: true, FileDownload: true, FrontendOnly: true, NginxDirManage: true, NginxFileRename: true, NginxInstall: true, ProxyAutoRestart: true,
		LatencyProbe: true, JarPreflight: true, SafeDeploy: true, NacosInstall: true, TomcatInstall: true, NacosManage: true,
		BinaryServiceInstall: true, BinaryPackages: true, NacosMode: true, NacosDatabase: true, RemoveFiles: true, DiskMount: runtime.GOOS == "linux", SystemPackages: runtime.GOOS == "linux", ServiceConsole: true, CrestConsole: true, CrestDiscovery: true,
		JdkCertImport: true, JdkRegister: true, MachineEnv: true, SystemTime: true, TerminalExec: true, TerminalStream: true, Containers: true,
		MachineFiles: true, MachineFileAdvanced: true, MachineFileMkdir: true, MachineWebProxy: true, RelayPipeline: true, ResourceTune: true,
		ServiceUpdateTimes: true,
	}
}

// serveSession pushes status periodically and serves requests until the
// connection fails. Each request runs in its own goroutine so long transfers
// do not block later commands.
func (c *Connector) serveSession(s *controlSession) error {
	if err := c.pushSessionStatus(s); err != nil {
		return err
	}
	stopPush := make(chan struct{})
	defer close(stopPush)
	go func() {
		ticker := time.NewTicker(statusPushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopPush:
				return
			case <-c.stopCh:
				s.close()
				return
			case <-ticker.C:
				if err := c.pushSessionStatus(s); err != nil {
					s.close()
					return
				}
			}
		}
	}()
	for {
		msg, err := s.read()
		if err != nil {
			return err
		}
		if msg == nil {
			continue
		}
		if msg.Type == proto.TypeFileResponse && s.files != nil {
			s.files.deliver(msg)
			continue
		}
		if msg.Type != proto.TypeReq {
			continue
		}
		go c.serveRequest(s, msg)
	}
}

func (c *Connector) serveRequest(s *controlSession, m *proto.Message) {
	var downloaders []fileDownloader
	if s.files != nil {
		switch m.Action {
		case proto.ActionAgentUpdate:
			downloaders = append(downloaders, s.files.downloadUpgrade)
		case proto.ActionUpdateJar:
			downloaders = append(downloaders, s.files.downloadJar)
		case proto.ActionSystemPkgPreflight:
			files := s.files
			downloaders = append(downloaders, func(fileID, dst, wantSHA string, size int64, transferID string) error {
				return downloadSysPkgControlFile(files, fileID, dst, wantSHA, size, transferID)
			})
		default:
			downloaders = append(downloaders, s.files.download)
		}
	}
	data, err := c.handle(m, downloaders...)
	resp := &proto.Message{Type: proto.TypeResp, ID: m.ID}
	if err != nil {
		resp.Error = err.Error()
	} else {
		resp.OK = true
		resp.Data = data
		if statusChangingActions[m.Action] {
			// The Server caches the pushed status before it sees the reply, so
			// the page's next node list already shows the new state and times.
			_ = c.pushSessionStatus(s)
		}
	}
	_ = s.send(resp)
}

// statusChangingActions change a service's state or its backend/frontend
// files; a fresh status is pushed before their reply.
var statusChangingActions = map[string]bool{
	proto.ActionUpdateJar: true, proto.ActionRollback: true, proto.ActionPutFile: true,
	proto.ActionWriteFile: true, proto.ActionDeleteFile: true, proto.ActionRenameFile: true,
	proto.ActionCreateDir: true, proto.ActionMoveFile: true, proto.ActionWebRollback: true,
	proto.ActionRenameDir: true, proto.ActionAdd: true, proto.ActionUpsert: true,
	proto.ActionAddExisting: true, proto.ActionRemove: true, proto.ActionContainerDeploy: true,
	proto.ActionContainerUpdate: true, proto.ActionNacosInstall: true, proto.ActionTomcatInstall: true,
	proto.ActionBinaryServiceInstall: true,
}
