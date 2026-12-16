package agent

import (
	"encoding/json"

	"jarpilot/internal/proto"
)

// actionHandler serves one control-channel request. downloaders carries the
// in-session file transfer client when the connection supports it.
type actionHandler func(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error)

// actionHandlers maps every request action to its handler; see actions_*.go.
var actionHandlers map[string]actionHandler

func init() {
	relay := func(c *Connector, msg *proto.Message, _ []fileDownloader) (json.RawMessage, error) {
		return c.handleRelay(msg.Action, msg.Payload)
	}
	actionHandlers = map[string]actionHandler{
		// relay (jump-host TCP tunnels)
		proto.ActionRelayOpen:  relay,
		proto.ActionRelayRead:  relay,
		proto.ActionRelayWrite: relay,
		proto.ActionRelayClose: relay,
		// machine
		proto.ActionMachineArchiveCreate: handleMachineArchiveCreate,
		proto.ActionMachineArchiveDelete: handleMachineArchiveDelete,
		proto.ActionSystemPkgInfo:        handleSystemPkgInfo,
		proto.ActionSystemPkgPreflight:   handleSystemPkgPreflight,
		proto.ActionSystemPkgInstall:     handleSystemPkgInstall,
		proto.ActionSystemPkgOutput:      handleSystemPkgOutput,
		proto.ActionSystemPkgCancel:      handleSystemPkgCancel,
		proto.ActionMachinePutFile:       handleMachinePutFile,
		proto.ActionMachineFileChunk:     handleMachineFileChunk,
		proto.ActionMachineFiles:         handleMachineFiles,
		proto.ActionTerminalExec:         handleTerminalExec,
		proto.ActionContainerInfo:        handleContainerInfo,
		proto.ActionContainerDeploy:      handleContainerDeploy,
		proto.ActionContainerUpdate:      handleContainerUpdate,
		proto.ActionTerminalStart:        handleTerminalStart,
		proto.ActionTerminalRead:         handleTerminalRead,
		proto.ActionTerminalStop:         handleTerminalStop,
		proto.ActionSystemTimeGet:        handleSystemTimeGet,
		proto.ActionSystemTimeSet:        handleSystemTimeSet,
		proto.ActionMachineEnvGet:        handleMachineEnvGet,
		proto.ActionMachineEnvSet:        handleMachineEnvSet,
		proto.ActionPing:                 handlePing,
		proto.ActionListJavaProcesses:    handleListJavaProcesses,
		proto.ActionMachineReboot:        handleMachineReboot,
		proto.ActionMachineRebootStatus:  handleMachineRebootStatus,
		proto.ActionMachineRebootCancel:  handleMachineRebootCancel,
		proto.ActionSysInfo:              handleSysInfo,
		proto.ActionAgentUpdate:          handleAgentUpdate,
		proto.ActionAgentLog:             handleAgentLog,
		proto.ActionExportSpecs:          handleExportSpecs,
		proto.ActionResourceTuneGet:      handleResourceTuneGet,
		proto.ActionResourceTuneSet:      handleResourceTuneSet,
		// service
		proto.ActionJarPreflight:    handleJarPreflight,
		proto.ActionClearLogs:       handleClearLogs,
		proto.ActionAgentLogClear:   handleClearLogs,
		proto.ActionNginxLogClear:   handleClearLogs,
		proto.ActionInspectExisting: handleInspectExisting,
		proto.ActionAddExisting:     handleAddExisting,
		proto.ActionList:            handleList,
		proto.ActionGet:             handleGet,
		proto.ActionAdd:             handleAdd,
		proto.ActionUpsert:          handleUpsert,
		proto.ActionRemove:          handleRemove,
		proto.ActionRemovePlan:      handleRemovePlan,
		proto.ActionDiskList:        handleDiskList,
		proto.ActionDiskDirs:        handleDiskDirs,
		proto.ActionDiskMount:       handleDiskMount,
		proto.ActionStart:           handleStart,
		proto.ActionStop:            handleStart,
		proto.ActionRestart:         handleStart,
		proto.ActionUpdateJar:       handleUpdateJar,
		proto.ActionDeleteBackup:    handleDeleteBackup,
		proto.ActionBackups:         handleBackups,
		proto.ActionSetBackupNote:   handleSetBackupNote,
		proto.ActionRollback:        handleRollback,
		proto.ActionLogs:            handleLogs,
		// files
		proto.ActionPutFile:       handlePutFile,
		proto.ActionListFiles:     handleListFiles,
		proto.ActionWebBackup:     handleWebBackup,
		proto.ActionWebBackups:    handleWebBackup,
		proto.ActionWebRollback:   handleWebRollback,
		proto.ActionRenameDir:     handleRenameDir,
		proto.ActionReadFile:      handleReadFile,
		proto.ActionReadFileChunk: handleReadFileChunk,
		proto.ActionRenameFile:    handleRenameFile,
		proto.ActionCreateDir:     handleCreateDir,
		proto.ActionMoveFile:      handleMoveFile,
		proto.ActionDeleteFile:    handleDeleteFile,
		proto.ActionWriteFile:     handleWriteFile,
		// db
		proto.ActionDBList:   handleDBList,
		proto.ActionDBSet:    handleDBSet,
		proto.ActionDBRename: handleDBRename,
		proto.ActionDBRemove: handleDBRemove,
		proto.ActionDBPing:   handleDBPing,
		proto.ActionDBQuery:  handleDBQuery,
		proto.ActionDBBatch:  handleDBBatch,
		proto.ActionDBData:   handleDBData,
		// install
		proto.ActionJdkList:              handleJdkList,
		proto.ActionJdkRegister:          handleJdkRegister,
		proto.ActionJdkUnregister:        handleJdkUnregister,
		proto.ActionJdkInstall:           handleJdkInstall,
		proto.ActionJdkCertImport:        handleJdkCertImport,
		proto.ActionNacosInstall:         handleNacosInstall,
		proto.ActionTomcatInstall:        handleTomcatInstall,
		proto.ActionNacosManage:          handleNacosManage,
		proto.ActionNacosDatabase:        handleNacosDatabase,
		proto.ActionBinaryServiceInstall: handleBinaryServiceInstall,
		proto.ActionJdkDelete:            handleJdkDelete,
		// proxy
		proto.ActionNginxGet:         handleNginxGet,
		proto.ActionCrestConsoleInfo: handleCrestConsoleInfo,
		proto.ActionNginxDiscover:    handleNginxDiscover,
		proto.ActionNginxSet:         handleNginxSet,
		proto.ActionNginxFiles:       handleNginxFiles,
		proto.ActionNginxRead:        handleNginxRead,
		proto.ActionNginxReadChunk:   handleNginxReadChunk,
		proto.ActionNginxWrite:       handleNginxWrite,
		proto.ActionNginxPutFile:     handleNginxPutFile,
		proto.ActionNginxLogList:     handleNginxLogList,
		proto.ActionNginxLogTail:     handleNginxLogTail,
		proto.ActionNginxDeleteFile:  handleNginxDeleteFile,
		proto.ActionNginxRenameFile:  handleNginxRenameFile,
		proto.ActionNginxRenameDir:   handleNginxRenameDir,
		proto.ActionNginxDeleteDir:   handleNginxDeleteDir,
		proto.ActionNginxExec:        handleNginxExec,
	}
}
